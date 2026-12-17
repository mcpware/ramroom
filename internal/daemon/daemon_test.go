package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mcpware/ramroom/internal/config"
	"github.com/mcpware/ramroom/internal/events"
	"github.com/mcpware/ramroom/internal/plat"
	"github.com/mcpware/ramroom/internal/queue"
	"github.com/mcpware/ramroom/internal/sessions"
	"github.com/mcpware/ramroom/internal/state"
	"github.com/mcpware/ramroom/internal/testkit"
)

func newD(e *testkit.Env) *Daemon {
	d := New(e.C, e.F)
	d.S = e.S
	e.S.Manual = d.manual.get // as New wires its own store (§14.2)
	d.adm.S = e.S             // the queue decides on the test's store and clock
	d.Now = e.Clock()
	d.T = sessions.NewTracker(e.C, e.F)
	d.T.Now = e.Clock()
	return d
}

// idleSession adds a Claude session idle for idleMin minutes, last talked to talkMin ago.
func idleSession(t *testing.T, e *testkit.Env, name string, idleMin, talkMin float64, mb float64, cwd string) int {
	pid := e.AddProc("claude", []string{"claude", "--remote-control", name}, mb, 1)
	nowMs := float64(e.Now.UnixNano()) / 1e6
	f := map[string]any{"pid": pid, "sessionId": "sid-" + name, "name": name, "cwd": cwd, "status": "idle",
		"statusUpdatedAt": nowMs - idleMin*60000, "startedAt": nowMs - talkMin*60000}
	b, _ := json.Marshal(f)
	os.MkdirAll(e.C.ClaudeSessionsDir, 0o700)
	if err := os.WriteFile(filepath.Join(e.C.ClaudeSessionsDir, fmt.Sprint(pid)+".json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	return pid
}

func targets(d *Daemon) []string {
	var out []string
	for _, a := range d.recent {
		out = append(out, a.Tier+":"+a.Target)
	}
	return out
}

// T5: emergency order. Registered unit → registered process → idle session
// (longest without talk first) → checkpoint job → other job; busy sessions never.
func TestT5Order(t *testing.T) {
	e := testkit.New(t)
	e.C.StopFirst = []config.StopFirst{{Name: "agent chrome", Unit: "agent-chrome.service", When: "queue"},
		{Name: "chrome", Process: "chrome", When: "danger"}}
	e.F.Units["agent-chrome.service"] = plat.UnitInfo{Active: true, MB: 900, StartedMin: 60}
	chrome := e.AddProc("chrome", []string{"chrome"}, 700, 1)
	e.AddProc("chrome", []string{"chrome", "--type=renderer"}, 300, chrome)
	oldPID := idleSession(t, e, "old", 120, 300, 400, "")
	olderPID := idleSession(t, e, "older", 120, 600, 400, "")
	busy := idleSession(t, e, "busy", 120, 900, 400, "")
	os.WriteFile(filepath.Join(e.C.ClaudeSessionsDir, fmt.Sprint(busy)+".json"),
		[]byte(fmt.Sprintf(`{"pid":%d,"sessionId":"b","name":"busy","status":"busy"}`, busy)), 0o600)
	e.Running("ck", 1000, 1500, 1500, time.Hour, func(j *state.Job) { j.Checkpoint = true })
	e.Running("plain", 1000, 3000, 3000, time.Hour, nil)
	d := newD(e)
	for i := 0; i < 7; i++ {
		d.Step(4, false)
	}
	got := targets(d)
	want := []string{"1-stop-first:agent-chrome.service", fmt.Sprintf("1-stop-first:proc-%d", chrome),
		fmt.Sprintf("2-idle-session:session-%d", olderPID), fmt.Sprintf("2-idle-session:session-%d", oldPID),
		"3-checkpoint-job:ck", "4-job:plain"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("order\n got %v\nwant %v", got, want)
	}
	if !e.F.Did("stopunit agent-chrome.service") || !e.F.Did(fmt.Sprintf("stopproc %d force=false", chrome)) {
		t.Fatalf("actions %v", e.F.Actions)
	}
}

func TestStopFirstSkipsZombieChrome(t *testing.T) {
	e := testkit.New(t)
	e.C.StopFirst = []config.StopFirst{{Name: "chrome", Process: "chrome", When: "danger"}}
	e.AddProc("chrome", nil, 0, 1)
	e.F.Proc[len(e.F.Proc)-1].Zombie = true
	d := newD(e)
	if a := d.Step(4, false); a != nil {
		t.Fatalf("zombie alone triggered action: %+v", a)
	}
	live := e.AddProc("chrome", []string{"chrome"}, 700, 1)
	if a := d.Step(4, false); a == nil || a.Tier != "1-stop-first" || a.Target != fmt.Sprintf("proc-%d", live) {
		t.Fatalf("wanted live Chrome PID %d, got %+v", live, a)
	}
}

// Public default: nothing registered → tier 1 is skipped entirely.
func TestNoStopFirstByDefault(t *testing.T) {
	e := testkit.New(t)
	e.AddProc("chrome", []string{"chrome"}, 3000, 1)
	e.Running("j", 1000, 2000, 2000, time.Hour, nil)
	d := newD(e)
	a := d.Step(4, false)
	if a == nil || a.Tier != "4-job" {
		t.Fatalf("Chrome must not be touched by default: %+v", a)
	}
}

// T29: within a tier, the job most over its own reservation goes first;
// a unit not started through ramroom counts all of its use as over.
func TestT29MostOverFirst(t *testing.T) {
	e := testkit.New(t)
	e.Running("A", 2000, 5000, 5000, 20*time.Minute, func(j *state.Job) { j.NeedMB = 2000 })
	e.Running("B", 4000, 4000, 4000, 20*time.Minute, nil)
	e.F.Slice = []plat.SliceUnit{{Unit: "x.service", MB: 2500, StartedAge: 60}}
	d := newD(e)
	for i := 0; i < 3; i++ {
		d.Step(4, false)
	}
	got := strings.Join(targets(d), ",")
	if got != "4-job:A,4-job:x.service,4-job:B" {
		t.Fatalf("order %s", got)
	}
}

// T30: checkpoint+restart → checkpoint only → no checkpoint, regardless of how much over.
func TestT30CheckpointRestartFirst(t *testing.T) {
	e := testkit.New(t)
	e.Running("cr", 1000, 1000, 1000, time.Hour, func(j *state.Job) { j.Checkpoint, j.Restart = true, true })
	e.Running("c", 1000, 4000, 4000, time.Hour, func(j *state.Job) { j.Checkpoint = true })
	e.Running("n", 1000, 6500, 6500, time.Hour, nil)
	d := newD(e)
	for i := 0; i < 3; i++ {
		d.Step(4, false)
	}
	if got := strings.Join(targets(d), ","); got != "3-checkpoint-job:cr,3-checkpoint-job:c,4-job:n" {
		t.Fatalf("order %s", got)
	}
	// stopping a ramroom job marks it, asks its supervisor, and stops it gracefully
	if _, ok := e.S.PopStopped("cr"); !ok {
		t.Fatal("stopped marker missing")
	}
	if _, ok := e.S.PopCtl("cr"); !ok {
		t.Fatal("ctl request missing")
	}
}

// T11/T12: a starving queue only stops idle "queue" entries;
// a just-started or recently used entry is spared; nothing is stopped when it
// would not make room.
func TestQueueStarved(t *testing.T) {
	setup := func(t *testing.T, started, used, headNeed float64) (*testkit.Env, *Daemon) {
		e := testkit.New(t)
		e.C.StopFirst = []config.StopFirst{{Name: "agent chrome", Unit: "agent-chrome.service", When: "queue",
			LastUsedFile: filepath.Join(e.C.StateDir, "last_used")}}
		e.F.Units["agent-chrome.service"] = plat.UnitInfo{Active: true, MB: 3000, StartedMin: started}
		os.WriteFile(e.C.StopFirst[0].LastUsedFile, nil, 0o600)
		mt := e.Now.Add(-time.Duration(used) * time.Minute)
		os.Chtimes(e.C.StopFirst[0].LastUsedFile, mt, mt)
		e.F.Mem.AvailMB = 5000
		e.Running("j", 1000, 1000, 1000, time.Hour, nil)
		idleSession(t, e, "idle", 120, 300, 1500, "")
		pid := e.AddProc("ramroom", nil, 1, 1)
		d := newD(e)
		qa := float64(e.Now.Add(-40 * time.Minute).Unix())
		d.Q.Add(&queue.Entry{Job: &state.Job{ID: "head", Label: "big", Prio: 3, NeedMB: headNeed, ClientPID: pid, ClientStart: uint64(pid),
			Created: qa, QueuedAt: qa}, Prio: 3, QueuedAt: qa})
		return e, d
	}
	t.Run("slice cannot fit even after browser closes", func(t *testing.T) {
		e, d := setup(t, 60, 60, 2000)
		room := 1500.0
		e.F.SliceRoom = &room
		d.Tick()
		if e.F.Did("stopunit agent-chrome.service") {
			t.Fatal(e.F.Actions)
		}
	})
	t.Run("disk wait never reclaims a browser", func(t *testing.T) {
		if runtime.GOOS != "linux" {
			t.Skip("Linux background guard")
		}
		e, d := setup(t, 60, 60, 2000)
		e.C.BackgroundDisk = 1e15
		d.Tick()
		if e.F.Did("stopunit agent-chrome.service") {
			t.Fatal(e.F.Actions)
		}
	})
	t.Run("idle agent chrome stopped", func(t *testing.T) {
		e, d := setup(t, 60, 60, 2000)
		d.Tick()
		if !e.F.Did("stopunit agent-chrome.service") {
			t.Fatalf("actions %v", e.F.Actions)
		}
	})
	t.Run("just started chrome and idle session spared", func(t *testing.T) {
		e, d := setup(t, 2, 60, 2000)
		logs := testkit.CaptureLog(t)
		d.Tick()
		if e.F.Did("stopunit agent-chrome.service") || len(d.recent) != 0 || len(logs("queue_starved")) != 1 || logs("queue_starved")[0]["acted"] != false {
			t.Fatalf("recent %v actions %v", targets(d), e.F.Actions)
		}
	})
	t.Run("recently used chrome spared", func(t *testing.T) {
		e, d := setup(t, 60, 3, 2000)
		d.Tick()
		if e.F.Did("stopunit agent-chrome.service") {
			t.Fatalf("actions %v", e.F.Actions)
		}
	})
	t.Run("not enough to make room: nothing", func(t *testing.T) {
		// short = FLOOR 4096 + 5000 − 3000 = 6096 MB; chrome 3000 + session 1500 = 4500 cannot cover it
		e, d := setup(t, 60, 60, 5000)
		e.F.Mem.AvailMB = 3000
		d.Tick()
		for _, a := range e.F.Actions {
			if strings.HasPrefix(a, "stop") {
				t.Fatalf("must not stop anything: %v", e.F.Actions)
			}
		}
	})
	t.Run("never jobs", func(t *testing.T) {
		e, d := setup(t, 2, 2, 2000) // chrome spared
		os.RemoveAll(e.C.ClaudeSessionsDir)
		d.Tick()
		for _, a := range e.F.Actions {
			if strings.HasPrefix(a, "stop ") {
				t.Fatalf("queue path stopped a job: %v", e.F.Actions)
			}
		}
	})
}

// T28: daily sessions are never reaped for a queue, and only after every other
// idle session in an emergency.
func TestT28DailySessions(t *testing.T) {
	e := testkit.New(t)
	daily := t.TempDir()
	e.C.DailyDirs = []string{daily}
	studyPID := idleSession(t, e, "study", 120, 900, 500, daily)
	researchPID := idleSession(t, e, "research", 120, 300, 500, "/tmp")
	d := newD(e)
	d.Step(4, false)
	d.Step(4, false)
	got := targets(d)
	if len(got) != 2 || got[0] != fmt.Sprintf("2-idle-session:session-%d", researchPID) ||
		got[1] != fmt.Sprintf("2-idle-session:session-%d", studyPID) {
		t.Fatalf("emergency order %v", got)
	}
	e2 := testkit.New(t)
	e2.C.DailyDirs = []string{daily}
	idleSession(t, e2, "study", 120, 900, 500, daily)
	d2 := newD(e2)
	if a := d2.Step(2, true); a != nil {
		t.Fatalf("queue reaped a daily session: %+v", a)
	}
}

// Reaping idle sessions can be turned off.
func TestReapOff(t *testing.T) {
	e := testkit.New(t)
	e.C.ReapIdleClaudeSessions = false
	idleSession(t, e, "idle", 120, 300, 500, "")
	d := newD(e)
	if a := d.Step(4, false); a != nil {
		t.Fatalf("reaping is off: %+v", a)
	}
}

// T29 (spec-ramd-go §4): a protected entry is spared even in an emergency.
func TestProtectedStopFirst(t *testing.T) {
	e := testkit.New(t)
	pf := filepath.Join(e.C.StateDir, "protect")
	e.C.StopFirst = []config.StopFirst{{Name: "agent chrome", Unit: "agent-chrome.service", When: "queue", ProtectUntilFile: pf}}
	e.F.Units["agent-chrome.service"] = plat.UnitInfo{Active: true, MB: 900, StartedMin: 60}
	os.WriteFile(pf, []byte(fmt.Sprint(e.Now.Unix()+3600)), 0o600)
	e.Running("j", 1000, 2000, 2000, time.Hour, nil)
	d := newD(e)
	if a := d.Step(4, false); a == nil || a.Tier != "4-job" {
		t.Fatalf("protected unit stopped: %+v", a)
	}
	os.WriteFile(pf, []byte(fmt.Sprint(e.Now.Unix()-1)), 0o600) // expired
	d2 := newD(e)
	if a := d2.Step(4, false); a == nil || a.Tier != "1-stop-first" {
		t.Fatalf("expired protection: %+v", a)
	}
}

// Emergency needs Consecutive dangerous readings, then waits Settle between actions.
func TestEmergencyStreakAndSettle(t *testing.T) {
	e := testkit.New(t)
	e.Running("a", 1000, 2000, 2000, time.Hour, nil)
	e.Running("b", 1000, 1500, 1500, time.Hour, nil)
	e.F.Mem.AvailMB = 1500 // below HARD
	d := newD(e)
	if d.Tick() != nil {
		t.Fatal("one reading is not enough")
	}
	if a := d.Tick(); a == nil {
		t.Fatal("second reading acts")
	}
	e.Now = e.Now.Add(2 * time.Second)
	if d.Tick() != nil {
		t.Fatal("must settle")
	}
	e.Now = e.Now.Add(e.C.Settle)
	if d.Tick() == nil {
		t.Fatal("after settle, next step")
	}
	var ds state.DaemonState
	state.ReadJSON(e.C.DaemonFile(), &ds)
	if !ds.Emergency {
		t.Fatal("daemon.json should say emergency")
	}
}

// Shadow mode decides but never acts and writes no shared state.
func TestShadow(t *testing.T) {
	e := testkit.New(t)
	e.Running("a", 1000, 2000, 2000, time.Hour, nil)
	e.F.Mem.AvailMB = 1500
	d := newD(e)
	d.Shadow = true
	d.Tick()
	a := d.Tick()
	if a == nil || !a.DryRun || len(e.F.Actions) != 0 {
		t.Fatalf("shadow acted: %+v %v", a, e.F.Actions)
	}
	if _, err := os.Stat(e.C.DaemonFile()); err == nil {
		t.Fatal("shadow wrote daemon.json")
	}
}

// Usage tracker: a spike between reads counts because the platform peak rose.
func TestUsageTrackerNewPeak(t *testing.T) {
	e := testkit.New(t)
	j := e.Running("k", 1000, 100, 100, time.Minute, nil)
	d := newD(e)
	for i, v := range [][2]float64{{100, 100}, {120, 900}, {130, 900}} {
		e.SetUsage(j, v[0], v[1])
		d.usage.sample(d, []*state.Job{j}, 1000+float64(i))
	}
	d.usage.sample(d, []*state.Job{j}, 1013)
	rec, ok := d.usage.record("k") // in memory, no file (spec-ramd-go §13.2)
	if !ok {
		t.Fatal("no record")
	}
	max := 0.0
	for _, s := range rec.Samples {
		if s[1] > max {
			max = s[1]
		}
	}
	if max != 900 || rec.Since != 1000 {
		t.Fatalf("rec %+v", rec)
	}
	if m, _ := filepath.Glob(filepath.Join(e.C.UsageDir(), "*")); len(m) != 0 {
		t.Fatalf("usage files written: %v", m)
	}
	d.usage.sample(d, nil, 1020)
	if _, ok := d.usage.record("k"); ok {
		t.Fatal("record of a finished job should be dropped")
	}
}

// spec-ramd-go §7: runaway needs all three conditions.
func TestRunawayJudge(t *testing.T) {
	c := config.ForTest(t.TempDir())
	feed := func(fn func(s float64) float64, secs int) *runawayTracker {
		r := newRunawayTracker()
		for s := 0; s <= secs; s++ {
			r.add("j", float64(s), fn(float64(s)))
		}
		return r
	}
	// 400 MB/min for 4 minutes (1200 MB in the 3-minute window), 2 GB free → flagged.
	// (300 MB/min only grows 900 MB in 3 minutes: under the 1 GB rule, correctly not flagged.)
	r := feed(func(s float64) float64 { return 500 + 400*s/60 }, 240)
	if hit, why := r.judge("j", 240, 2000, c); !hit {
		t.Fatal("steady growth should be flagged")
	} else if !strings.Contains(why, "每分鐘升") {
		t.Fatal(why)
	}
	// grows to 2 GB then flat → not flagged
	r = feed(func(s float64) float64 { return min(2000, 500+20*s) }, 240)
	if hit, _ := r.judge("j", 240, 2000, c); hit {
		t.Fatal("plateau is not runaway")
	}
	// Only two minutes of samples, but the §17.4 fast rule exhausts 2000 MB in 100 s.
	r = feed(func(s float64) float64 { return 500 + 20*s }, 120)
	if hit, why := r.judge("j", 120, 2000, c); !hit || !strings.Contains(why, "快規則") {
		t.Fatal("expected fast rule:", why)
	}
	// steady growth but lots of free RAM → would not fill within 10 min
	r = feed(func(s float64) float64 { return 500 + 400*s/60 }, 240)
	if hit, _ := r.judge("j", 240, 50000, c); hit {
		t.Fatal("plenty of room: not runaway")
	}
	// grows less than 1 GB in the window → not flagged
	r = feed(func(s float64) float64 { return 500 + 1*s }, 240)
	if hit, _ := r.judge("j", 240, 500, c); hit {
		t.Fatal("small growth is not runaway")
	}
}

// observe: log only. act: notify the owner, stop first in an emergency, freeze below FLOOR.
func TestRunawayActions(t *testing.T) {
	run := func(action string) (*testkit.Env, *Daemon, *state.Job) {
		e := testkit.New(t)
		e.C.RunawayAction = action
		e.Running("other", 1000, 5000, 5000, time.Hour, nil)
		j := e.Running("hog", 500, 500, 0, time.Hour, func(j *state.Job) { j.OwnerSession = "S1" })
		d := newD(e)
		e.F.Mem.AvailMB = 3500 // below FLOOR, above HARD: no emergency
		for s := 0; s <= 240; s++ {
			e.SetUsage(j, 500+400*float64(s)/60, 0)
			d.Tick()
			e.Now = e.Now.Add(time.Second)
		}
		return e, d, j
	}
	e, d, j := run("observe")
	if !d.runaway.flagged[j.ID] || len(events.Since(e.C.EventsFile(), 0)) != 0 || e.F.Jobs[plat.Key(j.Handle)].Frozen {
		t.Fatal("observe must only log")
	}
	e, d, j = run("act")
	evs := events.Since(e.C.EventsFile(), 0)
	if len(evs) < 1 || evs[0].Kind != "runaway" || evs[0].Session != "S1" {
		t.Fatalf("act must notify: %+v", evs)
	}
	if !e.F.Jobs[plat.Key(j.Handle)].Frozen {
		t.Fatal("act below FLOOR freezes")
	}
	e.F.Mem.AvailMB = 1000
	d.Tick()
	d.Tick()
	if len(d.recent) == 0 || d.recent[0].Tier != "0-runaway" || d.recent[0].Target != "hog" {
		t.Fatalf("runaway goes first: %v", targets(d))
	}
	if e.F.Jobs[plat.Key(j.Handle)].Frozen {
		t.Fatal("thawed before stopping so it can save")
	}
	// QA #1: still flagged and still below FLOOR on the next ticks, but it was
	// asked to stop: it must stay thawed so its SIGTERM handler can run.
	e.F.Mem.AvailMB = 3500
	for i := 0; i < 5; i++ {
		e.Now = e.Now.Add(time.Second)
		d.Tick()
	}
	if e.F.Jobs[plat.Key(j.Handle)].Frozen {
		t.Fatalf("re-frozen after the stop request: %v", e.F.Actions)
	}
}

// QA #16: a daemon that died with a job frozen; the next daemon thaws it.
func TestThawLeftoverFrozen(t *testing.T) {
	e := testkit.New(t)
	j := e.Running("fz", 500, 500, 0, time.Hour, nil)
	e.F.Jobs[plat.Key(j.Handle)].Frozen = true
	state.WriteJSON(e.C.FrozenFile(), []string{"fz"})
	d := newD(e)
	d.thawLeftovers()
	if e.F.Jobs[plat.Key(j.Handle)].Frozen {
		t.Fatal("leftover frozen job not thawed")
	}
}

// Runaway freezing never happens during danger (spec §7: below FLOOR but not dangerous).
func TestNoFreezeInDanger(t *testing.T) {
	e := testkit.New(t)
	e.C.RunawayAction = "act"
	j := e.Running("hog", 500, 500, 0, time.Hour, nil)
	d := newD(e)
	e.F.Mem.AvailMB = 1500 // below HARD: danger
	for s := 0; s <= 240; s++ {
		e.SetUsage(j, 500+400*float64(s)/60, 0)
		d.checkRunaway([]*state.Job{j}, plat.MemInfo{AvailMB: 1500}, float64(e.Now.Unix()), true)
		e.Now = e.Now.Add(time.Second)
	}
	if e.F.Jobs[plat.Key(j.Handle)].Frozen {
		t.Fatal("froze during danger")
	}
}

// Windows: no freezing; runaway is notify-only.
func TestRunawayNoFreezePlatform(t *testing.T) {
	e := testkit.New(t)
	e.F.NoFreeze = true
	e.C.RunawayAction = "act"
	j := e.Running("hog", 500, 500, 0, time.Hour, nil)
	d := newD(e)
	e.F.Mem.AvailMB = 3500
	for s := 0; s <= 240; s++ {
		e.SetUsage(j, 500+400*float64(s)/60, 0)
		d.Tick()
		e.Now = e.Now.Add(time.Second)
	}
	if d.runaway.frozen[j.ID] {
		t.Fatal("must not record a freeze that cannot happen")
	}
}

// Orphan: supervisor dead, job alive → force stop. A job that ignores a
// graceful stop is force-stopped after JobStopTimeout.
func TestOrphanAndEscalate(t *testing.T) {
	e := testkit.New(t)
	j := e.Running("o", 1000, 500, 500, time.Hour, nil)
	// kill the supervisor process
	var keep []plat.Proc
	for _, p := range e.F.Proc {
		if p.PID != j.ClientPID {
			keep = append(keep, p)
		}
	}
	e.F.Proc = keep
	d := newD(e)
	d.Tick()
	if !e.F.Did(fmt.Sprintf("stop %s force=true", plat.Key(j.Handle))) {
		t.Fatalf("orphan not force-stopped: %v", e.F.Actions)
	}
	e2 := testkit.New(t)
	j2 := e2.Running("slow", 1000, 3000, 3000, time.Hour, nil)
	e2.F.Mem.AvailMB = 1500
	d2 := newD(e2)
	d2.Tick()
	d2.Tick()
	e2.F.Mem.AvailMB = 20000
	e2.Now = e2.Now.Add(e2.C.JobStopTimeout + 10*time.Second)
	d2.Tick()
	if !e2.F.Did(fmt.Sprintf("stop %s force=true", plat.Key(j2.Handle))) {
		t.Fatalf("no escalation: %v", e2.F.Actions)
	}
}

// QA #5: a starving queue never stops a registered program that just started.
func TestQueueSparesJustStartedProcess(t *testing.T) {
	for _, tc := range []struct {
		age  float64
		stop bool
	}{{1, false}, {60, true}} {
		e := testkit.New(t)
		e.C.StopFirst = []config.StopFirst{{Name: "slack", Process: "slack", When: "queue"}}
		pid := e.AddProc("slack", []string{"slack"}, 3000, 1)
		e.F.AgeMin[pid] = tc.age
		e.F.Mem.AvailMB = 5000
		rpid := e.AddProc("ramroom", nil, 1, 1)
		d := newD(e)
		qa := float64(e.Now.Add(-40 * time.Minute).Unix())
		d.Q.Add(&queue.Entry{Job: &state.Job{ID: "head", NeedMB: 2000, ClientPID: rpid, ClientStart: uint64(rpid), QueuedAt: qa},
			Prio: 3, QueuedAt: qa})
		d.Tick()
		if got := e.F.Did(fmt.Sprintf("stopproc %d force=false", pid)); got != tc.stop {
			t.Fatalf("age %v: stopped=%v actions %v", tc.age, got, e.F.Actions)
		}
	}
}

// QA #6: a registered program that ignores the graceful stop is force-stopped later.
func TestStopFirstEscalates(t *testing.T) {
	e := testkit.New(t)
	e.C.StopFirst = []config.StopFirst{{Name: "app", Process: "app", When: "danger"}}
	pid := e.AddProc("app", []string{"app"}, 3000, 1)
	d := newD(e)
	d.Step(4, false)
	// it ignored SIGTERM: put it back
	e.F.Proc = append(e.F.Proc, plat.Proc{PID: pid, PPID: 1, PGID: pid, Start: uint64(pid), Name: "app", Args: []string{"app"}})
	e.Now = e.Now.Add(e.C.JobStopTimeout + time.Second)
	d.escalate(nil)
	if !e.F.Did(fmt.Sprintf("stopproc %d force=true", pid)) {
		t.Fatalf("no force stop: %v", e.F.Actions)
	}
}

// QA #17: with its supervisor alive, a job is asked through ctl only.
func TestStopJobGoesThroughSupervisor(t *testing.T) {
	e := testkit.New(t)
	j := e.Running("s", 1000, 2000, 2000, time.Hour, nil)
	d := newD(e)
	d.stopJob(j, "test")
	if len(e.F.Actions) != 0 {
		t.Fatalf("signalled directly: %v", e.F.Actions)
	}
	if _, ok := e.S.PopCtl("s"); !ok {
		t.Fatal("no ctl request")
	}
	// no supervisor: the daemon asks the platform itself
	var keep []plat.Proc
	for _, p := range e.F.Proc {
		if p.PID != j.ClientPID {
			keep = append(keep, p)
		}
	}
	e.F.Proc = keep
	d.stopJob(j, "test")
	if !e.F.Did(fmt.Sprintf("stop %s force=false", plat.Key(j.Handle))) {
		t.Fatalf("orphan not stopped: %v", e.F.Actions)
	}
}

// spec-ramd-go §6.6: an args entry stops only the browser an AI drives, never
// the user's own Chrome of the same name, and never a helper on its own.
func TestStopFirstArgs(t *testing.T) {
	e := testkit.New(t)
	e.C.StopFirst = []config.StopFirst{{Name: "AI browser", Args: "--remote-debugging-port", When: "danger"}}
	own := e.AddProc("chrome", []string{"/opt/google/chrome/chrome", "--profile-directory=Default"}, 2500, 1)
	e.AddProc("chrome", []string{"/opt/google/chrome/chrome", "--type=renderer", "--remote-debugging-port=9223"}, 900, own)
	agent := e.AddProc("chrome", []string{"/opt/google/chrome/chrome", "--remote-debugging-port=9223", "--user-data-dir=/x"}, 600, 1)
	e.Running("j", 1000, 2000, 2000, time.Hour, nil)
	d := newD(e)
	a := d.Step(4, false)
	if a == nil || a.Tier != "1-stop-first" && !strings.HasPrefix(a.Tier, "1") {
		t.Fatalf("want tier 1 (the AI browser): %+v", a)
	}
	if !strings.Contains(a.Target, strconv.Itoa(agent)) || strings.Contains(a.Target, strconv.Itoa(own)) {
		t.Fatalf("stopped %q; want only pid %d (agent), never %d (own Chrome)", a.Target, agent, own)
	}
}

// process + args must both match; neither alone is enough.
func TestProcMatches(t *testing.T) {
	sf := config.StopFirst{Process: "chrome", Args: "--enable-automation"}
	for _, c := range []struct {
		p    plat.Proc
		main bool
		all  bool
	}{
		{plat.Proc{Name: "chrome", Args: []string{"chrome", "--enable-automation"}}, true, true},
		{plat.Proc{Name: "chromium", Args: []string{"chromium", "--enable-automation"}}, false, false},
		{plat.Proc{Name: "chrome", Args: []string{"chrome"}}, false, false},
		{plat.Proc{Name: "chrome", Args: []string{"chrome", "--type=gpu-process", "--enable-automation"}}, false, false},
	} {
		if got := procMatch(sf, c.p, true); got != c.main {
			t.Errorf("main-only %v: got %v", c.p.Args, got)
		}
		if got := procMatch(sf, c.p, false); got != c.all {
			t.Errorf("all %v: got %v", c.p.Args, got)
		}
	}
	// a name-only entry still raises oom_score_adj on its helpers (renderers hold the memory)
	name := config.StopFirst{Process: "chrome"}
	helper := plat.Proc{Name: "chrome", Args: []string{"chrome", "--type=renderer"}}
	if procMatch(name, helper, true) || !procMatch(name, helper, false) {
		t.Error("name entry: helper must be skipped for stopping but kept for oom_score_adj")
	}
}

// The public default entry (spec-ramd-go §6.6): any of the three automation
// flags, browsers only.
func TestDefaultStopFirstEntry(t *testing.T) {
	sf := config.DefaultStopFirst()
	for _, c := range []struct {
		name string
		args []string
		want bool
	}{
		{"chrome", []string{"/opt/google/chrome/chrome", "--remote-debugging-port=9223"}, true},
		{"chromium", []string{"chromium", "--remote-debugging-pipe", "--no-sandbox"}, true},
		{"msedge.exe", []string{"msedge.exe", "--enable-automation"}, true},
		{"chrome", []string{"/opt/google/chrome/chrome", "--profile-directory=Default"}, false}, // opened by a person
		{"code", []string{"code", "--remote-debugging-port=9229"}, false},                       // not a browser
		{"chrome", []string{"chrome", "--type=renderer", "--enable-automation"}, false},         // a helper
	} {
		if got := procMatches(sf, plat.Proc{Name: c.name, Args: c.args}); got != c.want {
			t.Errorf("%s %v: got %v, want %v", c.name, c.args, got, c.want)
		}
	}
}

// spec-ramd-go §7.1: a process a Claude session started without ramroom is
// watched; ramroom's own subtree is not counted again; anything flagged gets
// oom_score_adj 1000 in both modes; act notifies the session and stops the
// whole tree first in an emergency.
func TestLooseRunaway(t *testing.T) {
	run := func(action string) (*testkit.Env, *Daemon, int, int, int) {
		e := testkit.New(t)
		e.C.RunawayAction = action
		claude := idleSession(t, e, "work", 0, 0, 300, "/w")
		bash := e.AddProc("bash", []string{"bash", "-c", "python3 big.py"}, 5, claude)
		py := e.AddProc("python3", []string{"python3", "big.py"}, 500, bash)
		rr := e.AddProc("ramroom", []string{"ramroom", "run", "--", "python3", "x.py"}, 5, claude)
		rrKid := e.AddProc("python3", []string{"python3", "x.py"}, 500, rr)
		d := newD(e)
		e.F.Mem.AvailMB = 3500 // below FLOOR, not an emergency
		for s := 0; s <= 240; s++ {
			for i := range e.F.Proc {
				if e.F.Proc[i].PID == py || e.F.Proc[i].PID == rrKid {
					e.F.Proc[i].RSSMB = 500 + 400*float64(s)/60
				}
			}
			d.Tick()
			e.Now = e.Now.Add(time.Second)
		}
		return e, d, bash, py, rrKid
	}
	for _, action := range []string{"observe", "act"} {
		e, d, bash, py, rrKid := run(action)
		var keys []string
		for k := range d.loose {
			keys = append(keys, k)
		}
		key := fmt.Sprintf("loose-%d-%d", bash, bash)
		if len(keys) != 1 || keys[0] != key || !d.runaway.flagged[key] {
			t.Fatalf("%s: loose jobs %v, flagged %v; want only %s flagged (ramroom subtree and claude itself are not loose jobs)", action, keys, d.runaway.flagged, key)
		}
		if e.F.OOMAdj[py] != 1000 || e.F.OOMAdj[bash] != 1000 || e.F.OOMAdj[rrKid] == 1000 {
			t.Fatalf("%s: oom adj py=%d bash=%d ramroom child=%d; want 1000, 1000, not 1000", action, e.F.OOMAdj[py], e.F.OOMAdj[bash], e.F.OOMAdj[rrKid])
		}
		ev := events.Since(e.C.EventsFile(), 0)
		if action == "observe" {
			if len(ev) != 0 {
				t.Fatalf("observe must not notify: %+v", ev)
			}
			continue
		}
		if len(ev) != 1 || ev[0].Session != "sid-work" || ev[0].Kind != "runaway" || !strings.Contains(ev[0].Text, fmt.Sprintf("pid %d", py)) || !strings.Contains(ev[0].Text, "python3 big.py") {
			t.Fatalf("act: want one runaway notice to sid-work naming pid %d: %+v", bash, ev)
		}
		e.F.Mem.AvailMB = 1000 // emergency
		var a *Action
		for i := 0; i < 3 && (a == nil || !strings.HasPrefix(a.Tier, "0")); i++ {
			a = d.Tick()
			e.Now = e.Now.Add(time.Second)
		}
		if a == nil || a.Tier != "0-runaway" || a.Target != key {
			t.Fatalf("act emergency: %+v, want tier 0 on %s", a, key)
		}
		if !e.F.Did(fmt.Sprintf("stopproc %d force=false", bash)) || !e.F.Did(fmt.Sprintf("stopproc %d force=false", py)) {
			t.Fatalf("whole tree must be asked to stop: %v", e.F.Actions)
		}
	}
}

// A ramroom subcommand that is not job machinery (the _hog test helper) is an
// ordinary process for §7.1; the supervisor and wrappers are not.
func TestIsRamroom(t *testing.T) {
	for _, c := range []struct {
		args []string
		want bool
	}{
		{[]string{"/x/ramroom", "run", "--mem", "1G", "--", "python3"}, true},
		{[]string{"ramroom", "_exec", "abc"}, true},
		{[]string{"ramroom", "watch"}, true},
		{[]string{"/tmp/d/ramroom", "_hog", "--mb", "1500"}, false},
		{[]string{"python3", "run"}, false},
	} {
		if got := isRamroom(plat.Proc{Name: "x", Args: c.args}); got != c.want {
			t.Errorf("%v: got %v want %v", c.args, got, c.want)
		}
	}
}

func TestStrayUnitReportedAndSpared(t *testing.T) {
	e := testkit.New(t)
	logs := testkit.CaptureLog(t)
	d := newD(e)
	e.F.Slice = []plat.SliceUnit{{Unit: "ramroom-unregistered.scope", MB: 300, StartedAge: 12}}
	d.Tick()
	var st Status
	if !state.ReadJSON(e.C.StatusFile(), &st) || len(st.Strays) != 1 || len(logs("stray_unit")) != 1 || st.Strays[0] != e.F.Slice[0] {
		t.Fatal(st.Strays, logs("stray_unit"))
	}
	// housekeeping never stops it; in danger it is a tier-4 candidate like any unit not started through ramroom
	if e.F.Did("stopunit ramroom-unregistered.scope") {
		t.Fatalf("housekeeping stopped stray: %v", e.F.Actions)
	}
	if a := d.Step(4, false); a == nil || a.Target != "ramroom-unregistered.scope" {
		t.Fatalf("danger step: %+v", a)
	}
}

func TestStrayPythonScope(t *testing.T) {
	e := testkit.New(t)
	units := []plat.SliceUnit{{Unit: "ramd-old.scope"}, {Unit: "ramroom-new.scope"}, {Unit: "ramroom-owned.scope"}, {Unit: "user.scope"}}
	jobs := []*state.Job{{Handle: plat.Handle{Unit: "ramroom-owned.scope"}}}
	if got := e.S.StrayUnits(jobs, units); len(got) != 1 || got[0] != units[1] {
		t.Fatal(got)
	}
	e.S.ReadDir = filepath.Join(t.TempDir(), "ramd")
	if got := e.S.StrayUnits(jobs, units); len(got) != 2 || got[0] != units[0] || got[1] != units[1] {
		t.Fatal(got)
	}
}
