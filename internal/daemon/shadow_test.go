package daemon

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/mcpware/ramroom/internal/config"
	"github.com/mcpware/ramroom/internal/plat"
	"github.com/mcpware/ramroom/internal/state"
	"github.com/mcpware/ramroom/internal/testkit"
)

func TestShadowInputIsolation(t *testing.T) {
	e := testkit.New(t)
	d := newD(e)
	d.Shadow = true
	input := config.ForTest(filepath.Join(t.TempDir(), "observed[1]"))
	if err := input.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	d.S.ReadDir = input.StateDir
	pid := e.AddProc("foreign-supervisor", nil, 1, 1)
	job := state.Job{ID: "foreign", ClientPID: pid, NeedMB: 700}
	write := func(file string, v any) {
		t.Helper()
		if err := state.WriteJSON(file, v); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{input.RunningDir(), input.QueueDir()} {
		write(filepath.Join(dir, "foreign.json"), job)
		write(filepath.Join(dir, "dead.json"), state.Job{ID: "dead"})
	}
	write(filepath.Join(input.UsageDir(), "foreign.json"), state.UsageRecord{T: d.nowF(), Samples: [][2]float64{{d.nowF(), 321}}})
	write(input.StatusFile(), map[string]any{"jobs": []any{map[string]any{"id": "foreign", "mb": 123}},
		"sessions": []any{map[string]any{"name": "holding", "status": "idle", "status_age_min": 500, "talk_age_min": 500, "reapable": false, "why_not": "holding job"}}})
	write(filepath.Join(e.C.RunningDir(), "own.json"), state.Job{ID: "own", ClientPID: pid})
	write(filepath.Join(e.C.UsageDir(), "foreign.json"), state.UsageRecord{Lifetime: 9999})
	d.Tick()
	d.thawAll() // the shutdown reader also used to unlink dead rows
	jobs, tickets := d.S.RunningJobs(), d.queued()
	if len(jobs) != 1 || jobs[0].ID != "foreign" || len(tickets) != 1 || tickets[0].ID != "foreign" {
		t.Fatalf("jobs=%+v tickets=%+v", jobs, tickets)
	}
	if cur, peak := d.S.Cur(jobs[0]); cur != 123 || peak != 321 {
		t.Fatalf("observed current/peak %v/%v", cur, peak)
	}
	if ss := d.sessions(nil); len(ss) != 1 || d.T.Reapable(ss[0]) != "holding job" {
		t.Fatalf("lost reported eligibility: %+v", ss)
	}
	for _, dir := range []string{input.RunningDir(), input.QueueDir()} {
		if _, err := os.Stat(filepath.Join(dir, "dead.json")); err != nil {
			t.Fatalf("dead input removed: %v", err)
		}
	}
	// Even if another caller runs the write-side helpers, it owns only the
	// daemon's paths. In particular, migrating history may create learned.json.
	d.S.UnregisterRunning("foreign")
	d.S.RemoveUsage("foreign")
	if err := os.WriteFile(d.C.HistoryFile(), []byte("{\"label\":\"mine\",\"peak_mb\":100}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	d.S.LearnedAll()
	if _, err := os.Stat(e.C.LearnedFile()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(input.LearnedFile()); !os.IsNotExist(err) {
		t.Fatal("learned migration targeted input")
	}
	if _, err := os.Stat(filepath.Join(input.UsageDir(), "foreign.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(input.RunningDir(), "foreign.json")); err != nil {
		t.Fatal(err)
	}
	// Python replaces status.json between ticks.
	write(input.StatusFile(), map[string]any{"jobs": []any{map[string]any{"id": "foreign", "mb": 160}}})
	d.Tick()
	if cur, _ := d.S.Cur(jobs[0]); cur != 160 || len(d.sessions(nil)) != 0 {
		t.Fatalf("old snapshot survived: current=%v", cur)
	}
}

func TestReadStateShadowObservesLooseRunaway(t *testing.T) {
	e := testkit.New(t)
	d := newD(e)
	d.Shadow = true
	d.S.ReadDir = t.TempDir()
	read := testkit.CaptureLog(t)

	parent := e.AddProc("codex", []string{"codex"}, 100, 1)
	pid := e.AddProc("python3", []string{"python3", "big.py"}, 500, parent)
	child := &e.F.Proc[len(e.F.Proc)-1]
	e.F.Mem.AvailMB = 3500
	for elapsed := time.Duration(0); elapsed <= e.C.RunawayWindow; elapsed += 5 * time.Second {
		child.RSSMB = 500 + 400*elapsed.Minutes()
		d.Tick()
		e.Now = e.Now.Add(5 * time.Second)
	}

	got := read("runaway_observed")
	if len(got) != 1 || got[0]["pid"] != float64(pid) || got[0]["loose"] != true || got[0]["shadow"] != true {
		t.Fatalf("want one shadow observation for loose pid %d, got %v", pid, got)
	}
	if len(e.F.OOMAdj) != 0 || len(e.F.Actions) != 0 {
		t.Fatalf("shadow changed processes: oom adjustments %v, actions %v", e.F.OOMAdj, e.F.Actions)
	}
	if entries, err := os.ReadDir(d.S.ReadDir); err != nil || len(entries) != 0 {
		t.Fatalf("foreign state directory: entries %v, error %v", entries, err)
	}
}

func TestReadStateShadowObservesRegisteredRunawayOnce(t *testing.T) {
	for _, mode := range []string{"systemd", "pgroup"} {
		t.Run(mode, func(t *testing.T) {
			e := testkit.New(t)
			d := newD(e)
			d.Shadow = true
			input := config.ForTest(t.TempDir())
			if err := input.EnsureDirs(); err != nil {
				t.Fatal(err)
			}
			d.S.ReadDir = input.StateDir
			read := testkit.CaptureLog(t)

			ai := e.AddProc("claude", []string{"claude"}, 100, 1)
			shell := e.AddProc("bash", []string{"bash"}, 5, ai)
			client := e.AddProc("python3", []string{"python3", "ramd", "run"}, 5, shell)
			wrapper := e.AddProc("python3", []string{"python3", "-I", "ramd", "_exec", "job"}, 5, client)
			worker := e.AddProc("python3", []string{"python3", "publish.py"}, 500, wrapper)
			job := state.Job{ID: "job", ClientPID: client, Handle: plat.Handle{Mode: mode}}
			if mode == "systemd" {
				job.Handle.Unit = "ramd-publish.scope"
				e.F.UnitOf[wrapper] = job.Handle.Unit
				e.F.UnitOf[worker] = job.Handle.Unit
			} else {
				job.Handle.PGID = wrapper // AddProc gives the wrapper its own PGID.
				e.F.Proc[len(e.F.Proc)-1].PGID = wrapper
			}
			loose := e.AddProc("python3", []string{"python3", "loose.py"}, 500, ai)
			if err := state.WriteJSON(filepath.Join(input.RunningDir(), "job.json"), job); err != nil {
				t.Fatal(err)
			}
			e.F.Mem.AvailMB = 3500
			for elapsed := time.Duration(0); elapsed <= e.C.RunawayWindow+5*time.Second; elapsed += 5 * time.Second {
				mb := 500 + 400*elapsed.Minutes()
				for i, p := range e.F.Proc {
					if p.PID == worker || p.PID == loose {
						e.F.Proc[i].RSSMB = mb
					}
				}
				status := map[string]any{"jobs": []any{map[string]any{"id": job.ID, "mb": mb}}}
				if err := state.WriteJSON(input.StatusFile(), status); err != nil {
					t.Fatal(err)
				}
				d.Tick()
				e.Now = e.Now.Add(5 * time.Second)
			}
			got := read("runaway_observed")
			var registeredSeen, looseSeen bool
			for _, event := range got {
				if event["loose"] == true {
					looseSeen = event["pid"] == float64(loose)
				} else {
					registeredSeen = event["job"] == job.ID
				}
			}
			if len(got) != 2 || !registeredSeen || !looseSeen {
				t.Fatalf("want one observation for job %s and one for loose pid %d, got %v", job.ID, loose, got)
			}
		})
	}
}

func TestShadowRejectsOverlappingOutputsBeforeEnsureDirs(t *testing.T) {
	input := t.TempDir()
	e := testkit.New(t)
	d := newD(e)
	d.Shadow, d.Once, d.S.ReadDir = true, true, input
	for _, dst := range []string{input, filepath.Join(input, "new", "state")} {
		d.C.StateDir = dst
		if err := d.Run(); err == nil {
			t.Fatalf("accepted output %s", dst)
		}
	}
	if entries, err := os.ReadDir(input); err != nil || len(entries) != 0 {
		t.Fatalf("input was initialized: %v %v", entries, err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	own := t.TempDir()
	link := filepath.Join(own, "alias")
	if err := os.Symlink(input, link); err != nil {
		t.Fatal(err)
	}
	if err := checkShadowDirs(filepath.Join(link, "new"), input); err == nil {
		t.Fatal("symlinked ancestor bypassed isolation")
	}
	target := filepath.Join(input, "ramd.log")
	log := filepath.Join(own, "ramroom-shadow.log")
	if err := os.WriteFile(target, []byte("python"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(target, log); err != nil {
		t.Fatal(err)
	}
	if err := checkShadowDirs(own, input); err == nil {
		t.Fatal("hard-linked log bypassed isolation")
	}
}
