package runner

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/mcpware/ramroom/internal/msg"
	"github.com/mcpware/ramroom/internal/plat"
	"github.com/mcpware/ramroom/internal/state"
	"github.com/mcpware/ramroom/internal/testkit"
)

// §16.12: the variant key is the whole command after the same preprocessing as DeriveLabel.
func TestDeriveVariant(t *testing.T) {
	cases := []struct {
		argv []string
		want string
	}{
		{[]string{"python3", "alloc.py", "900"}, "python3 alloc.py 900"},
		{[]string{"env", "FOO=1", "nice", "-n", "10", "python3", "alloc.py", "1300"}, "python3 alloc.py 1300"},
		{[]string{"bash", "-c", "cd /x && OMP=4 python3 alloc.py 900 | tee log"}, "python3 alloc.py 900"},
		{[]string{"timeout", "60", "go", "test", "./x"}, "go test ./x"},
		{[]string{"uv", "run", "python", "t.py", "--n", "5"}, "python t.py --n 5"},
		{[]string{"python3", "t.py", "a b"}, `python3 t.py "a b"`},
		{[]string{"env"}, ""},
	}
	for _, c := range cases {
		if got := DeriveVariant(c.argv); got != c.want {
			t.Errorf("%q: got %q want %q", c.argv, got, c.want)
		}
	}
	if DeriveVariant([]string{"python3", "t.py", "a b"}) == DeriveVariant([]string{"python3", "t.py", "a", "b"}) {
		t.Error("an argument with a space must not equal two arguments")
	}
}

// §16.12 acceptance: alloc.py runs at 900 MB three times, then the same script
// at 1300 MB reserves at least 900 (the label's highest); after that run the
// same arguments use the 1300 record.
func TestVariantEstimateOrder(t *testing.T) {
	e := testkit.New(t)
	a := admitter(e)
	v900 := DeriveVariant([]string{"python3", "alloc.py", "900"})
	v1300 := DeriveVariant([]string{"python3", "alloc.py", "1300"})
	label := DeriveLabel([]string{"python3", "alloc.py", "1300"})
	for i := 0; i < 3; i++ {
		e.S.RecordRun(state.HistoryRec{T: float64(i), Label: label, Variant: v900, PeakMB: []float64{850, 867, 900}[i], Secs: 5})
	}
	n := a.Estimate(label, v1300, 0, false)
	if n.MB < 900 || n.Source != "label_max" || n.Ref != "alloc.py" {
		t.Fatalf("new arguments: %+v", n)
	}
	if txt := NeedSourceText(n.Source, n.Ref, n.MB); !strings.Contains(txt, "alloc.py 以前最高，呢組參數未見過") {
		t.Fatalf("label_max text: %q", txt)
	}
	if n := a.Estimate(label, v900, 0, false); n.Source != "variant" || n.MB != 900 {
		t.Fatalf("seen arguments: p90 of 850, 867, 900: %+v", n)
	}
	e.S.RecordRun(state.HistoryRec{T: 4, Label: label, Variant: v1300, PeakMB: 1300, Secs: 7})
	n = a.Estimate(label, v1300, 0, false)
	if n.MB != 1300 || n.Source != "variant" || !n.Known {
		t.Fatalf("after the 1300 run: %+v", n)
	}
	if txt := NeedSourceText(n.Source, n.Ref, n.MB); !strings.Contains(txt, "呢條指令以前用過") {
		t.Fatalf("variant text: %q", txt)
	}
	// --mem still wins when larger (spec-ramd §3.4)
	if n := a.Estimate(label, v1300, 2000, true); n.MB != 2000 || n.Source != "declared" {
		t.Fatalf("--mem above: %+v", n)
	}
	if n := a.Estimate(label, "python3 alloc.py 5000", 500, true); n.MB != 1300 || n.Source != "label_max" {
		t.Fatalf("--mem below the label max: %+v", n)
	}
	// step (3) and (4) unchanged
	if n := a.Estimate("other.py", "python3 other.py", 0, false); n.Source != "unknown" || n.MB != e.C.UnknownNeedMB {
		t.Fatalf("never seen: %+v", n)
	}
}

// §16.12: the fast lane only trusts a record of this very command.
func TestVariantFastLane(t *testing.T) {
	e := testkit.New(t)
	a := admitter(e)
	e.S.RecordRun(state.HistoryRec{T: 1, Label: "small.py", Variant: "python3 small.py 1", PeakMB: 100, Secs: 1})
	j := queued(e, "seen", "small.py", 0, false, "")
	n := a.Estimate("small.py", "python3 small.py 1", 0, false)
	j.NeedMB, j.NeedKnown, j.NeedSource = n.MB, n.Known, n.Source
	if !a.IsFastLane(j) {
		t.Fatalf("same command, 100 MB: fast lane: %+v", n)
	}
	n = a.Estimate("small.py", "python3 small.py 2", 0, false)
	j.NeedMB, j.NeedKnown, j.NeedSource = n.MB, n.Known, n.Source
	if a.IsFastLane(j) {
		t.Fatalf("new arguments must not use the fast lane: %+v", n)
	}
	n = a.Estimate("small.py", "python3 small.py 2", 50, true) // --mem below the label max: still step (2)
	j.NeedMB, j.NeedKnown, j.NeedSource = n.MB, n.Known, n.Source
	if a.IsFastLane(j) {
		t.Fatalf("label max with --mem: no fast lane: %+v", n)
	}
}

// §16.12: a learned.json from before variants still gives the label layer.
func TestVariantOldLearnedFile(t *testing.T) {
	e := testkit.New(t)
	a := admitter(e)
	old := `{"alloc.py":{"peaks":[850,867,900],"secs":[5,5,5],"t":10,"last_peak":900,"last_lower":false}}`
	if err := os.WriteFile(e.C.LearnedFile(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	n := a.Estimate("alloc.py", "python3 alloc.py 900", 0, false)
	if n.MB != 900 || n.Source != "label_max" {
		t.Fatalf("old file: %+v", n)
	}
}

// §16.2 with §16.12: a waiting sibling released by the first one's record takes the variant's p90.
func TestVariantSiblingRelease(t *testing.T) {
	e := testkit.New(t)
	a := admitter(e)
	j := queued(e, "w", "new.py", 1024, false, "unknown")
	j.Variant = "python3 new.py 1"
	e.S.RecordRun(state.HistoryRec{T: 1, Label: "new.py", Variant: "python3 new.py 2", PeakMB: 3000})
	e.S.RecordRun(state.HistoryRec{T: 2, Label: "new.py", Variant: "python3 new.py 1", PeakMB: 800})
	if r := a.siblingWait(j); r != "" || j.NeedMB != 800 || j.NeedSource != "variant" {
		t.Fatalf("variant: %q %+v", r, j)
	}
	k := queued(e, "k", "new.py", 1024, false, "unknown")
	k.Variant = "python3 new.py 9"
	if r := a.siblingWait(k); r != "" || k.NeedMB != 3000 || k.NeedSource != "label_max" {
		t.Fatalf("label max: %q %+v", r, k)
	}
}

func TestOverrideRunHint(t *testing.T) {
	for _, tc := range []struct {
		lang  string
		count int
		mem   string
		want  bool
	}{
		{"yue", 3, "8G", true}, {"en", 3, "8G", true}, {"en", 2, "8G", false}, {"en", 3, "2G", true},
	} {
		e, _, setAvail := queueEnv(t)
		setAvail(1000)
		e.C.NoAutostart = true
		logs := testkit.CaptureLog(t)
		cmd := []string{"python3", "alloc.py", "900"}
		label, variant := DeriveLabel(cmd), DeriveVariant(cmd)
		for i := 0; i < tc.count; i++ {
			e.S.RecordRun(state.HistoryRec{Label: label, Variant: variant, PeakMB: 1024})
		}
		e.S.RecordRun(state.HistoryRec{Label: label, Variant: "python3 alloc.py 1300", PeakMB: 7000})
		r := New(e.C, e.F, "ramroom")
		msg.SetLang(tc.lang)
		var buf strings.Builder
		r.Stderr = &buf
		r.Run(Options{Cmd: cmd, Mem: tc.mem, MaxWait: 0})
		declared, _, _ := ParseSizeMB(tc.mem)
		expected := declared
		if tc.count >= 3 {
			expected = 1024
		}
		requests := logs("run_request")
		if len(requests) != 1 || requests[0]["need_mb"] != expected {
			t.Fatalf("reservation: %v", requests)
		}
		events := logs("mem_overridden")
		if !tc.want {
			if len(events) != 0 || strings.Contains(buf.String(), "You declared") {
				t.Fatal(tc, events, buf.String())
			}
			continue
		}
		if len(events) != 1 || events[0]["variant"] != variant || events[0]["record_count"] != 3.0 || events[0]["max_peak_mb"] != 1024.0 || events[0]["declared_mb"] != declared {
			t.Fatal(events)
		}
		want := fmt.Sprintf("You declared %.1f GB. Across its last 3 runs, this command peaked at 1.0 GB. Queuing with 1.0 GB.", declared/1024)
		if tc.lang == "yue" {
			want = "你報 8.0 GB，呢條指令最近 3 次最高 1.0 GB，用 1.0 GB 排隊"
		}
		if !strings.Contains(buf.String(), want) || strings.Count(buf.String(), want) != 1 {
			t.Fatal(buf.String())
		}
	}
}

func TestWrapperLabelAndVariant(t *testing.T) {
	for _, prefix := range []string{"time -v -o x.txt", "/usr/bin/time --output x -f fmt --format fmt", "setsid -f", "taskset -c 0-3", "taskset ff", "unshare -r", "unshare --propagation private -R /tmp/root"} {
		argv := append(strings.Fields(prefix), "python3", "a.py")
		if l, v := DeriveLabel(argv), DeriveVariant(argv); l != "a.py" || v != "python3 a.py" {
			t.Errorf("%s: %s / %s", prefix, l, v)
		}
	}
}

type completedScope struct {
	plat.Running
	spec plat.JobSpec
	rc   int
	s    *state.Store
}

func (r completedScope) Handle() plat.Handle { return plat.Handle{Mode: "systemd", Unit: r.spec.Unit} }
func (r completedScope) MaxRSSMB() float64   { return 0 }
func (r completedScope) Wait() (int, error) {
	peak := 5432.0
	return 99, r.s.WriteResult(r.spec.ID, state.Result{PeakMB: &peak, RC: r.rc, OOMKills: 1})
}

type scopeFake struct {
	*plat.Fake
	rc int
	s  *state.Store
}

func (p scopeFake) Start(spec plat.JobSpec) (plat.Running, error) {
	return completedScope{spec: spec, rc: p.rc, s: p.s}, nil
}

func TestScopeResultRecorded(t *testing.T) {
	for _, rc := range []int{0, 137} {
		e, _, avail := queueEnv(t)
		avail(30000)
		e.C.NoAutostart = true
		log := testkit.CaptureLog(t)
		r := New(e.C, scopeFake{e.F, rc, e.S}, "ramroom")
		if got := r.Run(Options{Cmd: []string{"worker"}, MaxWait: 3}); got != rc {
			t.Fatal(got)
		}
		end := log("job_end")
		if len(end) != 1 || end[0]["oom_kill"] != (rc != 0) || end[0]["peak_mb"] != 5432.0 || (len(log("oom_child")) == 1) != (rc == 0) {
			t.Fatal(end, log("oom_child"))
		}
	}
}

func TestVariantOverrideUsesPeaksAndP90(t *testing.T) {
	e := testkit.New(t)
	a := admitter(e)
	record := func(peak float64) {
		t.Helper()
		if err := e.S.RecordRun(state.HistoryRec{Label: "worker", Variant: "worker arg", PeakMB: peak, Secs: 1}); err != nil {
			t.Fatal(err)
		}
	}
	record(0)
	record(10)
	record(10)
	if n := a.Estimate("worker", "worker arg", 8000, true); n.MB != 8000 {
		t.Fatal("only two recorded peaks", n)
	}
	for i := 0; i < 7; i++ {
		record(10)
	}
	record(1000)
	if n := a.Estimate("worker", "worker arg", 8000, true); n.MB != 10 || n.Source != "variant" {
		t.Fatal("variant p90", n)
	}
	if n := a.Estimate("worker", "worker new", 8000, true); n.MB != 8000 {
		t.Fatal("new variant", n)
	}
	if n := a.Estimate("never-seen", "never-seen", 1, true); n.MB != 1 {
		t.Fatal("unknown estimate", n)
	}
}
