package daemon

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mcpware/ramroom/internal/plat"
	"github.com/mcpware/ramroom/internal/state"
	"github.com/mcpware/ramroom/internal/testkit"
)

func TestCulpritBeforeIdle(t *testing.T) {
	for _, mode := range []string{"stop", "freeze", "flat", "safe", "shadow", "dry-run"} {
		t.Run(mode, func(t *testing.T) {
			e := testkit.New(t)
			logs := testkit.CaptureLog(t)
			e.C.Consecutive = 2
			e.C.RunawayAction = "observe"
			d := newD(e)
			d.Shadow, d.DryRun = mode == "shadow", mode == "dry-run"
			e.F.NoFreeze = mode == "stop"
			idle := idleSession(t, e, "idle", 120, 300, 400, "")
			j := e.Running("job", 1000, 1050, 0, 0, nil)
			e.F.Mem.AvailMB = 20000
			d.Tick()
			e.Now = e.Now.Add(60 * time.Second)
			if mode != "flat" {
				e.SetUsage(j, 1100, 0) // over reservation, below the runaway threshold
			}
			if mode != "safe" {
				e.F.Mem.AvailMB = 1000
			}
			if a := d.Tick(); a != nil {
				t.Fatalf("acted before confirmed danger: %+v", a)
			}
			e.Now = e.Now.Add(time.Second)
			a := d.Tick()
			if mode == "safe" {
				if a != nil || len(logs("kill")) != 0 {
					t.Fatal("tier 0 outside danger", a)
				}
				return
			}
			if mode == "flat" {
				if a == nil || a.Target != fmt.Sprintf("session-%d", idle) {
					t.Fatal("expected idle session", a)
				}
				return
			}
			if a == nil || a.Tier != "0-runaway" || a.Target != j.ID {
				t.Fatal("expected tier 0 job", a)
			}
			f := logs("kill")
			if len(f) != 1 || f[0]["usage_mb"] != 1100.0 || f[0]["reservation_mb"] != 1000.0 || f[0]["growth_mb"] != 50.0 || f[0]["growth_s"] != 61.0 {
				t.Fatal("tier 0 evidence", f)
			}
			_, stopped := d.S.PopStopped(j.ID)
			frozen := e.F.Jobs[plat.Key(j.Handle)].Frozen
			if stopped != (mode == "stop") || frozen != (mode == "freeze") {
				t.Fatalf("stopped=%v frozen=%v", stopped, frozen)
			}
			if !d.acting() && (len(e.F.Actions) != 0 || f[0]["dry_run"] != true) {
				t.Fatal("simulated decision", e.F.Actions, f)
			}
		})
	}
}

func TestFastLooseCulpritCompetesWithJob(t *testing.T) {
	for _, jobMB := range []float64{2000, 5000} {
		t.Run(fmt.Sprint(jobMB), func(t *testing.T) {
			e := testkit.New(t)
			logs := testkit.CaptureLog(t)
			e.C.Consecutive = 1
			e.C.RunawayAction = "observe"
			d := newD(e)
			ai := idleSession(t, e, "ai", 120, 300, 400, "")
			pid := e.AddProc("python", []string{"python", "big.py"}, 1000, ai)
			looseID := fmt.Sprintf("loose-%d-%d", pid, pid)
			j := e.Running("job", 1000, 1000, 0, 0, nil)
			e.F.Mem.AvailMB = 20000
			d.Tick()
			e.Now = e.Now.Add(30 * time.Second)
			e.SetUsage(j, jobMB, 0)
			for i := range e.F.Proc {
				if e.F.Proc[i].PID == pid {
					e.F.Proc[i].RSSMB = 4000
				}
			}
			e.F.Mem.AvailMB = 1000
			a := d.Tick()
			want := looseID
			if jobMB > 4000 {
				want = j.ID
			}
			if a == nil || a.Target != want || !d.runaway.flagged[looseID] {
				t.Fatal("expected", want, "got", a)
			}
			f := logs("kill")[0]
			cs := f["candidates"].([]any)
			if len(cs) != 2 || f["growth_s"] != 30.0 {
				t.Fatal(f)
			}
			if want == looseID && (f["reservation_mb"] != nil || !e.F.Did(fmt.Sprintf("stopproc %d force=false", pid))) {
				t.Fatal(f, e.F.Actions)
			}
		})
	}
}

func TestJobRunawayReservationAndFastRule(t *testing.T) {
	for _, fast := range []bool{false, true} {
		e := testkit.New(t)
		logs := testkit.CaptureLog(t)
		d := newD(e)
		avail := 4096.0
		if fast {
			avail = 8192
		}
		j := e.Running("pm42-receipts-replay", 10240, 0, 0, 0, nil)
		for s := 0; s <= 180; s++ {
			cur := 10240 + float64(s)*2048/180 // ends exactly at 120% despite meeting the window rule
			if fast {
				cur = 10240 + float64(s)*6.5*1024/60
			}
			e.SetUsage(j, cur, 0)
			d.checkRunaway([]*state.Job{j}, plat.MemInfo{AvailMB: avail}, float64(s), false)
			if d.runaway.flagged[j.ID] {
				if !fast || s != 30 || !strings.Contains(d.runaway.why[j.ID], "快規則") {
					t.Fatalf("flag at %d: %s", s, d.runaway.why[j.ID])
				}
				break
			}
		}
		if d.runaway.flagged[j.ID] != fast || (len(logs("runaway_observed")) > 0) != fast {
			t.Fatal("unexpected runaway result", fast)
		}
	}
}

func TestFrozenCulpritNextTick(t *testing.T) {
	for _, mode := range []string{"continued", "recovered", "below-floor", "shadow", "dry-run", "shadow-ended", "shadow-unsupported"} {
		t.Run(mode, func(t *testing.T) {
			e := testkit.New(t)
			e.Now = time.Now() // housekeep compares stop-marker mtimes against the test clock
			logs := testkit.CaptureLog(t)
			e.C.Consecutive = 1
			e.C.RunawayAction = "observe"
			d := newD(e)
			d.Shadow = strings.HasPrefix(mode, "shadow")
			d.DryRun = mode == "dry-run"
			e.F.NoFreeze = mode == "shadow-unsupported"
			idleSession(t, e, "idle", 120, 300, 400, "")
			j := e.Running("job", 1000, 1000, 0, 0, nil)
			e.F.Mem.AvailMB = 20000
			d.Tick()
			e.Now = e.Now.Add(30 * time.Second)
			e.SetUsage(j, 3000, 0)
			e.F.Mem.AvailMB = 1000
			if mode == "below-floor" {
				e.C.RunawayAction = "act"
				e.F.Mem.AvailMB = 3000
			}
			d.Tick()
			if mode == "below-floor" {
				if len(logs("freeze")) != 1 || len(logs("kill")) != 0 {
					t.Fatal("expected below-floor freeze")
				}
			} else {
				f := logs("kill")
				want := "freeze"
				if e.F.NoFreeze {
					want = "stop"
				}
				if len(f) != 1 || f[0]["action"] != want || f[0]["candidates"].([]any)[0].(map[string]any)["frozen"] != false {
					t.Fatal("first decision", f)
				}
			}
			if !d.acting() {
				t.Cleanup(func() {
					if len(e.F.Actions) != 0 || len(d.runaway.frozen) != 0 {
						t.Fatal("simulation acted", e.F.Actions, d.runaway.frozen)
					}
					if _, err := os.Stat(e.C.FrozenFile()); !os.IsNotExist(err) {
						t.Fatal("simulation touched frozen store", err)
					}
					if _, ok := d.S.PopStopped(j.ID); ok {
						t.Fatal("simulation marked job stopped")
					}
				})
			}
			if e.F.NoFreeze {
				return
			}
			if !d.jobFrozen(j.ID) {
				t.Fatal("missing frozen job")
			}
			e.Now = e.Now.Add(time.Minute + e.C.Settle)
			e.F.Mem.AvailMB = 1000
			switch mode {
			case "recovered":
				e.F.Mem.AvailMB = 20000
				if a := d.Tick(); a != nil || !e.F.Jobs[plat.Key(j.Handle)].Frozen {
					t.Fatal("expected job to stay frozen", a)
				}
				return
			case "shadow-ended":
				e.S.UnregisterRunning(j.ID)
				e.F.Mem.AvailMB = 20000
				d.Tick()
				if d.jobFrozen(j.ID) {
					t.Fatal("ended job still simulated frozen")
				}
				return
			}
			a := d.Tick()
			if a == nil || a.Tier != "0-runaway" || a.Target != j.ID {
				t.Fatal("expected tier-0 stop", a)
			}
			f := logs("kill")
			last := f[len(f)-1]
			if last["action"] != "stop" || last["growth_mb"] != 0.0 || last["candidates"].([]any)[0].(map[string]any)["frozen"] != true {
				t.Fatal(last)
			}
			if d.acting() {
				_, stopped := d.S.PopStopped(j.ID)
				if !stopped || e.F.Jobs[plat.Key(j.Handle)].Frozen {
					t.Fatalf("expected thaw and stop: marker=%v actions=%v decision=%+v", stopped, e.F.Actions, a)
				}
			}
		})
	}
}

// Reconstruct the two observed 60s growth intervals, not the missing intermediate samples.
func TestLaptopGuard(t *testing.T) {
	for _, tc := range []struct {
		name              string
		peak, gain, avail float64
		stop              bool
	}{
		{"dec12", 16251, 9784, 1427, true}, {"dec13", 17082, 13000, 1921, true},
		{"slow", 17082, 510, 1427, false}, {"healthy", 17082, 13000, 8000, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := testkit.New(t)
			e.C.Consecutive = 2
			e.C.GuardedEmergency = true
			e.C.ReapIdleClaudeSessions = false
			e.C.RunawayAction = "act"
			d := newD(e)
			ai := e.AddProc("codex", []string{"codex"}, 100, 1)
			pid := e.AddProc("python3", []string{"python3", "-"}, tc.peak-tc.gain, ai)
			e.F.Mem.AvailMB = 20000
			d.Tick()
			e.Now = e.Now.Add(60 * time.Second)
			for i := range e.F.Proc {
				if e.F.Proc[i].PID == pid {
					e.F.Proc[i].RSSMB = tc.peak
				}
			}
			e.F.Mem.AvailMB = tc.avail
			if a := d.Tick(); a != nil {
				t.Fatal(a)
			}
			e.Now = e.Now.Add(time.Second)
			a := d.Tick()
			if e.F.Did(fmt.Sprintf("stopproc %d force=false", pid)) != tc.stop {
				t.Fatal(a, e.F.Actions)
			}
		})
	}
}
func TestGuardedManagedGrowth(t *testing.T) {
	e := testkit.New(t)
	e.C.GuardedEmergency = true
	e.C.RunawayAction = "act"
	d := newD(e)
	j := e.Running("long", 1000, 1050, 0, 0, nil)
	e.F.Mem.AvailMB = 20000
	d.Tick()
	e.Now = e.Now.Add(time.Minute)
	e.SetUsage(j, 5000, 0)
	e.F.Mem.AvailMB = 3200
	d.Tick()
	if d.jobFrozen(j.ID) || d.culpritStep([]*state.Job{j}, d.nowF(), 1000) != nil {
		t.Fatal(e.F.Actions)
	}
}
