package runner

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mcpware/ramroom/internal/plat"
	"github.com/mcpware/ramroom/internal/queue"
	"github.com/mcpware/ramroom/internal/state"
	"github.com/mcpware/ramroom/internal/testkit"
)

func learnedTable(rows map[string][]float64) state.Learned {
	l := state.Learned{}
	for k, v := range rows {
		l[k] = &state.LabelStat{Peaks: v}
	}
	return l
}

// §16.1 A: a never-seen label takes the median of similar labels' highest
// recent peaks: first two words, then first word; interpreters only the first.
func TestA16SimilarLabels(t *testing.T) {
	l := learnedTable(map[string][]float64{
		"go test ./a":         {900, 1000},
		"go test ./b":         {3000, 2500},
		"go test":             {2000},
		"go vet":              {500},
		"cargo build":         {4000},
		"cargo test":          {6000, 1000},
		"python3 old.py":      {8000},
		"python -m pkg.a":     {700},
		"python -m pkg.b":     {1300, 100},
		"node server.js":      {900},
		"empty":               {},
		"go generate ./never": nil,
	})
	cases := []struct {
		label string
		want  float64
		ref   string
		ok    bool
	}{
		{"go test ./x", 2000, "go test", true}, // tier 1: 1000, 3000, 2000 -> 2000
		{"go generate ./x", 1500, "go", true},  // tier 2: 1000, 3000, 2000, 500 -> (1000+2000)/2
		{"cargo", 5000, "cargo", true},         // one word: straight to tier 2 (4000, 6000)
		{"python3 new.py", 0, "", false},       // interpreter: no tier 2
		{"python -m pkg.c", 0, "", false},      // interpreter + option: "python -m" pools every module, so no estimate
		{"node other.js", 0, "", false},
		{"bash", 0, "", false},
		{"make all", 0, "", false},
	}
	for _, c := range cases {
		s, ok := SimilarNeedMB(l, c.label)
		if ok != c.ok || (ok && (s.MB != c.want || s.Ref != c.ref)) {
			t.Errorf("%q: got %+v %v, want %v %q %v", c.label, s, ok, c.want, c.ref, c.ok)
		}
	}
}

// §16.1: Estimate uses learned first, then similar (max with --mem), then the default.
func TestA16Estimate(t *testing.T) {
	e := testkit.New(t)
	a := admitter(e)
	for _, r := range []state.HistoryRec{{Label: "go test ./a", PeakMB: 1000}, {Label: "go test ./b", PeakMB: 3000},
		{Label: "go test", PeakMB: 2000}, {Label: "python3 old.py", PeakMB: 8000}} {
		e.S.RecordRun(r)
	}
	n := a.Estimate("go test ./x", "", 0, false)
	if n.MB != 2000 || n.Source != "similar" || n.Ref != "go test" || n.Known { // a guess: no fast lane
		t.Fatalf("similar: %+v", n)
	}
	if n := a.Estimate("go test ./x", "", 3000, true); n.MB != 3000 || n.Source != "declared" {
		t.Fatalf("--mem above similar: %+v", n)
	}
	if n := a.Estimate("go test ./x", "", 500, true); n.MB != 2000 || n.Source != "similar" {
		t.Fatalf("--mem below similar: %+v", n)
	}
	if n := a.Estimate("python3 new.py", "", 0, false); n.MB != e.C.UnknownNeedMB || n.Source != "unknown" || n.Known {
		t.Fatalf("interpreter, never seen: %+v", n)
	}
	if n := a.Estimate("go test ./a", "", 0, false); n.MB != 1000 || n.Source != "label_max" {
		t.Fatalf("the label's own peak wins over similar: %+v", n)
	}
	if got := NeedSourceText(n.Source, "", 1000); got == "" {
		t.Fatal("learned has a text")
	}
	if got := NeedSourceText("similar", "go test", 2150); !strings.Contains(got, "go test") || !strings.Contains(got, "2.1") {
		t.Fatalf("similar text: %q", got)
	}
}

// queued returns a waiting job whose client is alive, as the daemon holds it.
func queued(e *testkit.Env, id, label string, need float64, known bool, source string) *state.Job {
	pid := e.AddProc("ramroom", []string{"ramroom", "run"}, 5, 1)
	return &state.Job{ID: id, Label: label, Owner: "agent", NeedMB: need, NeedKnown: known, NeedSource: source,
		ClientPID: pid, ClientStart: uint64(pid), Prio: 3, QueuedAt: float64(e.Now.UnixNano()) / 1e9}
}

// §16.2 B / §16.10 B: two never-seen jobs of one label with no --mem: the
// second waits until the first ends (then uses the learned peak) or has run
// 120 s (then uses the first one's current use).
func TestB16SiblingWaits(t *testing.T) {
	e := testkit.New(t)
	a := admitter(e)
	first := queued(e, "first", "new.py", 1024, false, "unknown")
	if r := a.Decide(first, 3, 1, nil, first); r != "" {
		t.Fatalf("first starts: %q", r)
	}
	a.Admitted(first)
	// give the running first job a handle with a usage
	first.Handle = plat.Handle{Mode: "pgroup", PGID: 7001, PID: 7001}
	e.F.Jobs[plat.Key(first.Handle)] = &plat.FakeJob{CurMB: 3500, PeakMB: 3500, Alive: true}
	e.S.RegisterRunning(first)

	second := queued(e, "second", "new.py", 1024, false, "unknown")
	r := a.Decide(second, 3, 1, nil, second)
	if !strings.Contains(r, "同類工作（new.py）第一次行緊") || !strings.Contains(r, "2 分鐘") {
		t.Fatalf("second waits: %q", r)
	}
	e.Now = e.Now.Add(119 * time.Second)
	if r := a.Decide(second, 3, 1, nil, second); r == "" {
		t.Fatal("still waiting at 119 s")
	}
	e.Now = e.Now.Add(time.Second)
	if r := a.Decide(second, 3, 1, nil, second); r != "" {
		t.Fatalf("120 s: %q", r)
	}
	if second.NeedMB != 3500 || second.NeedSource != "sibling" {
		t.Fatalf("uses the first one's use: %+v", second)
	}

	// a label with --mem does not wait
	first.AdmittedAt = float64(e.Now.UnixNano()) / 1e9 // the first one counts as just started again
	e.S.RegisterRunning(first)
	decl := queued(e, "decl", "new.py", 2048, true, "declared")
	if r := a.Decide(decl, 3, 1, nil, decl); strings.Contains(r, "同類") {
		t.Fatalf("--mem does not wait: %q", r)
	}

	// the first one ends with a peak: a third waiting one takes the learned peak
	third := queued(e, "third", "new.py", 1024, false, "unknown")
	if r := a.Decide(third, 3, 1, nil, third); !strings.Contains(r, "同類") {
		t.Fatalf("third waits: %q", r)
	}
	e.S.UnregisterRunning("first")
	e.S.UnregisterRunning("second")
	e.S.RecordRun(state.HistoryRec{Label: "new.py", PeakMB: 3800, Secs: 30})
	if r := a.Decide(third, 3, 1, nil, third); r != "" {
		t.Fatalf("after the first ended: %q", r)
	}
	if third.NeedMB != 3800 || third.NeedSource != "label_max" || !third.NeedKnown { // §16.12: no variant recorded
		t.Fatalf("learned peak: %+v", third)
	}
}

// C helpers: a machine with 1000 MB of room where the head (1.8 GB) waits
// for a running 1000 MB job whose label is known to take bigSecs.
func cSetup(t *testing.T, bigSecs float64) (*testkit.Env, *Admitter, *state.Job) {
	e := testkit.New(t)
	e.F.Mem.AvailMB = e.C.FloorMB + 1000
	e.S.RecordRun(state.HistoryRec{Label: "label-R", PeakMB: 1000, Secs: bigSecs})
	big := e.Running("R", 1000, 1000, 1000, 0, nil)
	return e, admitter(e), big
}

// §16.3 C: the head's expected start T, and the two ways to skip ahead.
func TestC16BackfillRules(t *testing.T) {
	e, a, _ := cSetup(t, 600)
	head := queued(e, "head", "big", 1843, true, "declared")
	if r := a.Decide(head, 3, 1, nil, head); r == "" {
		t.Fatal("head does not fit yet")
	}
	now := float64(e.Now.UnixNano()) / 1e9
	p := a.HeadPlan(head)
	if !p.Known || p.T != now+600 || p.By != "label-R" {
		t.Fatalf("plan: %+v", p)
	}
	// (a) ends before T
	e.S.RecordRun(state.HistoryRec{Label: "short", PeakMB: 900, Secs: 60})
	if r := a.Decide(queued(e, "s", "short", 900, true, "learned"), 3, 2, []int{3}, head); r != "" {
		t.Fatalf("(a) ends before T: %q", r)
	}
	e.S.UnregisterRunning("s")
	// too long and eats what the head waits for
	e.S.RecordRun(state.HistoryRec{Label: "long", PeakMB: 900, Secs: 3600})
	if r := a.Decide(queued(e, "l", "long", 900, true, "learned"), 3, 2, []int{3}, head); !strings.Contains(r, "拖慢") {
		t.Fatalf("long job would delay the head: %q", r)
	}
	// (b) no duration record, but at T the head still fits beside it: 1000 + 1000 - 1843 = 157 spare
	if r := a.Decide(queued(e, "b", "nodur", 150, true, "declared"), 3, 2, []int{3}, head); r != "" {
		t.Fatalf("(b) fits beside the head at T: %q", r)
	}
	e.S.UnregisterRunning("b")
	if r := a.Decide(queued(e, "b2", "nodur", 300, true, "declared"), 3, 2, []int{3}, head); !strings.Contains(r, "拖慢") {
		t.Fatalf("(b) 300 MB would take the head's share: %q", r)
	}
	// not enough room for itself
	if r := a.Decide(queued(e, "x", "short", 1200, true, "declared"), 3, 2, []int{3}, head); r == "" {
		t.Fatal("1200 MB does not fit now")
	}
	// a higher priority ahead still blocks (T18)
	if r := a.Decide(queued(e, "h", "short", 900, true, "learned"), 3, 2, []int{1}, head); !strings.Contains(r, "優先") {
		t.Fatalf("priority: %q", r)
	}
}

// §16.3: T unknown (a running job without a duration record) -> only (b)
// and only up to BackfillMaxMB, as before.
func TestC16UnknownT(t *testing.T) {
	e := testkit.New(t)
	e.F.Mem.AvailMB = e.C.FloorMB + 2600
	e.Running("R", 3000, 3000, 3000, 0, nil) // label-R never finished: no duration
	a := admitter(e)
	head := queued(e, "head", "big", 5000, true, "declared")
	if p := a.HeadPlan(head); p.Known {
		t.Fatalf("T must be unknown: %+v", p)
	}
	e.S.RecordRun(state.HistoryRec{Label: "short", PeakMB: 500, Secs: 10})
	// 2600 + 3000 - 5000 = 600 spare once everything ends: a 500 MB job keeps the head's share
	if r := a.Decide(queued(e, "ok", "short", 500, true, "learned"), 3, 2, []int{3}, head); r != "" {
		t.Fatalf("(b) with T unknown: %q", r)
	}
	e.S.UnregisterRunning("ok")
	if r := a.Decide(queued(e, "no", "short2", 700, true, "declared"), 3, 2, []int{3}, head); !strings.Contains(r, "拖慢") {
		t.Fatalf("700 MB eats the head's share: %q", r)
	}
	// over BackfillMaxMB never passes while T is unknown
	if r := a.Decide(queued(e, "huge", "x", 2500, true, "declared"), 3, 2, []int{3}, head); !strings.Contains(r, "插隊上限") {
		t.Fatalf("over the backfill limit: %q", r)
	}
}

// §16.10 C: head 1.8 GB waiting; a 150 MB / 10 s job every 5 s. (a) jobs
// that end before T get in; (b) after the head waited 20 min none does
// (except the fast lane); the head finally starts. Simulated through the
// daemon's queue with one-second rounds.
func TestC16Acceptance(t *testing.T) {
	e, a, big := cSetup(t, 1800) // the big job ends after 30 min
	e.C.FastLaneMaxMB = 100      // 150 MB would otherwise be in the fast lane and never backfill
	e.S.RecordRun(state.HistoryRec{Label: "small", PeakMB: 150, Secs: 10})
	q := queue.NewServer(a)
	q.Now = e.Clock()
	start := e.Now
	head := queued(e, "head", "big", 1843, true, "declared")
	q.Add(&queue.Entry{Job: head, Prio: 3, QueuedAt: head.QueuedAt})
	ends := map[string]time.Time{}
	admittedAt := map[string]time.Duration{}
	n := 0
	for sec := 0; sec <= 1900; sec++ {
		e.Now = start.Add(time.Duration(sec) * time.Second)
		if sec == 1800 {
			e.S.UnregisterRunning(big.ID)
			e.F.Mem.AvailMB += 1000
		}
		for id, t := range ends {
			if !e.Now.Before(t) {
				e.S.UnregisterRunning(id)
				delete(ends, id)
			}
		}
		if sec%5 == 0 && sec < 1850 {
			n++
			j := queued(e, fmt.Sprintf("s%04d", n), "small", 150, true, "learned")
			q.Add(&queue.Entry{Job: j, Prio: 3, QueuedAt: j.QueuedAt})
		}
		before := map[string]bool{}
		for _, en := range q.Snapshot() {
			before[en.Job.ID] = true
		}
		q.Evaluate()
		after := map[string]bool{}
		for _, en := range q.Snapshot() {
			after[en.Job.ID] = true
		}
		for id := range before {
			if !after[id] {
				admittedAt[id] = time.Duration(sec) * time.Second
				if id != "head" {
					ends[id] = e.Now.Add(10 * time.Second)
				}
			}
		}
		if _, ok := admittedAt["head"]; ok {
			break
		}
	}
	h, ok := admittedAt["head"]
	if !ok || h != 1800*time.Second {
		t.Fatalf("head started at %v (ok=%v), want 30 min", h, ok)
	}
	early, late := 0, 0
	for id, at := range admittedAt {
		if id == "head" {
			continue
		}
		if at < 20*time.Minute {
			early++
		} else if at < h {
			late++
		}
	}
	t.Logf("head started at %v; %d small jobs skipped ahead before 20 min, %d after", h, early, late)
	if early < 200 {
		t.Fatalf("small jobs that end before T should backfill: %d", early)
	}
	if late != 0 {
		t.Fatalf("%d small jobs skipped ahead after the head waited 20 min", late)
	}
	// the fast lane is not affected by the 20-minute rule
	e.C.FastLaneMaxMB = 256
	e.Now = start.Add(25 * time.Minute)
	head3 := queued(e, "head3", "big", 1843, true, "declared")
	head3.QueuedAt = float64(start.UnixNano()) / 1e9
	if r := a.Decide(queued(e, "fast", "small", 150, true, "learned"), 3, 2, []int{3}, head3); r != "" {
		t.Fatalf("fast lane after 20 min: %q", r)
	}
	if r := a.Decide(queued(e, "slow", "short", 300, true, "declared"), 3, 2, []int{3}, head3); !strings.Contains(r, "20 分鐘") {
		t.Fatalf("no backfill after 20 min: %q", r)
	}
}

// §16.4 D / §16.10 D: the wait message says when the head is expected to
// start and how small the job would have to be to start now.
func TestD16WaitMessage(t *testing.T) {
	e, a, _ := cSetup(t, 600)
	head := queued(e, "head", "big", 1843, true, "declared")
	r := a.Decide(head, 3, 1, nil, head)
	eta := time.Unix(int64(float64(e.Now.Unix())+600), 0).Format("15:04")
	if !strings.Contains(r, "預計 "+eta+" 左右（等 label-R 完）") {
		t.Fatalf("eta missing: %q", r)
	}
	if !strings.Contains(r, "縮到 0.9 GB 或以下而家就入到（--mem 0.9G）") {
		t.Fatalf("shrink hint missing: %q", r)
	}
	// unknown T: no estimate; room 0: no shrink hint
	e2 := testkit.New(t)
	e2.F.Mem.AvailMB = e2.C.FloorMB
	e2.Running("R", 3000, 3000, 3000, 0, nil)
	a2 := admitter(e2)
	h2 := queued(e2, "head", "big", 1843, true, "declared")
	r = a2.Decide(h2, 3, 1, nil, h2)
	if strings.Contains(r, "預計") || strings.Contains(r, "縮到") {
		t.Fatalf("nothing to promise: %q", r)
	}
	// a job behind the head that is too big to skip ahead learns how small would pass
	e.S.RecordRun(state.HistoryRec{Label: "long", PeakMB: 900, Secs: 3600})
	r = a.Decide(queued(e, "l", "long", 2500, true, "declared"), 3, 2, []int{3}, head)
	if !strings.Contains(r, "縮到 0.1 GB") || !strings.Contains(r, "--mem 0.1G") { // (b): 1000 + 1000 - 1843 = 157 MB
		t.Fatalf("hint behind the head: %q", r)
	}
	if got := shrinkHint(300, 1000); !strings.Contains(got, "0.2 GB") || !strings.Contains(got, "--mem 0.2G") {
		t.Fatalf("GB hint: %q", got)
	}
	if got := shrinkHint(80, 1000); !strings.Contains(got, "80 MB") || !strings.Contains(got, "--mem 80M") {
		t.Fatalf("MB hint: %q", got)
	}
	if got := shrinkHint(0, 1000); got != "" {
		t.Fatalf("no room, no hint: %q", got)
	}
	if got := shrinkHint(1000, 1000); got != "" {
		t.Fatalf("not smaller than need: %q", got)
	}
}

// §16.10 A on a real laptop's history: RAMROOM_REAL_HISTORY=<history.jsonl>
// (read only; copied into a temp state dir). Skipped otherwise.
func TestA16RealHistory(t *testing.T) {
	src := os.Getenv("RAMROOM_REAL_HISTORY")
	if src == "" {
		t.Skip("set RAMROOM_REAL_HISTORY to a history.jsonl")
	}
	e := testkit.New(t)
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(e.C.HistoryFile(), b, 0o600)
	a := admitter(e)
	for _, label := range []string{"go test ./x", "npm ci", "python -m newmod", "python3 新.py", DeriveLabel([]string{"python3", "新.py"})} {
		n := a.Estimate(label, "", 0, false)
		t.Logf("%-20q -> %.0f MB source=%s ref=%q", label, n.MB, n.Source, n.Ref)
		if strings.HasPrefix(label, "python3 ") && (n.MB != e.C.UnknownNeedMB || n.Source != "unknown") {
			t.Errorf("%q: interpreter must not use tier 2: %+v", label, n)
		}
	}
}

type laptopPlatform struct{ *plat.Fake }

func (laptopPlatform) Name() string { return "linux-systemd" }

func TestGuardedHostAndSlice(t *testing.T) {
	e := testkit.New(t)
	e.C.GuardedEmergency = true
	e.C.Slice = "agents.slice"
	room := 500.0
	e.F.SliceRoom = &room
	e.F.Mem = plat.MemInfo{AvailMB: 1536, HostAvailableMB: 11500, LimitMB: 18432}
	p := laptopPlatform{e.F}
	m, err := Mem(e.C, p)
	if err != nil || m.AvailMB != 11500 {
		t.Fatal(m, err)
	}
	e.C.GuardedEmergency = false
	m, err = Mem(e.C, p)
	if err != nil || m.AvailMB != 1536 {
		t.Fatal(m, err)
	}
}
