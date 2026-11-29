package runner

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mcpware/ramroom/internal/msg"
	"github.com/mcpware/ramroom/internal/queue"
	"github.com/mcpware/ramroom/internal/state"
	"github.com/mcpware/ramroom/internal/testkit"
)

// §16.3 item 5 (front-end QA B1, its numbers): free 8000 MB, floor 4097 MB,
// nothing running. The head (6 GB) cannot start even with every ramroom job
// gone, so it does not block a job behind it that fits now; its message says
// so with the --mem that would fit; head_infeasible is logged.
func TestB1InfeasibleHeadDoesNotBlock(t *testing.T) {
	logOf := testkit.CaptureLog(t)
	e := testkit.New(t)
	e.C.FloorMB = 4097
	e.F.Mem.AvailMB = 8000
	a := admitter(e)
	head := queued(e, "head", "python3 report.py", 6144, true, "declared")
	r := a.Decide(head, 3, 1, nil, head)
	want := "呢個工作要 6.0 GB，就算 ramroom 其他工作全部完咗都唔夠位（其他程式用緊）；要等其他程式放位，或者縮到 3.8 GB（--mem 3.8G）"
	if !strings.Contains(r, want) {
		t.Fatalf("head message: %q", r)
	}
	if strings.Count(r, "--mem") != 1 {
		t.Fatalf("the shrink size is said once: %q", r)
	}
	// learned 1.5 GB, no run-time record: before §16.3 item 5 it waited behind the head
	e.S.RecordRun(state.HistoryRec{Label: "python3 crunch.py", PeakMB: 1508, Secs: 0})
	crunch := queued(e, "crunch", "python3 crunch.py", 1508, true, "label_max")
	if r := a.Decide(crunch, 3, 2, []int{3}, head); r != "" {
		t.Fatalf("a job that fits now passes an infeasible head: %q", r)
	}
	if got := logOf("head_infeasible"); len(got) == 0 || got[0]["head"] != "head" || got[0]["need_mb"] != 6144.0 ||
		got[0]["avail_mb"] != 8000.0 || got[0]["running_cur_mb"] != 0.0 || got[0]["floor_mb"] != 4097.0 {
		t.Fatalf("head_infeasible log: %v", got)
	}
	if got := logOf("backfill"); len(got) != 1 || got[0]["rule"] != "head_infeasible" {
		t.Fatalf("backfill log: %v", got)
	}
	// the 20-minute rule does not apply either: the head waits for other programs, not for jumpers
	e.Now = e.Now.Add(25 * time.Minute)
	if r := a.Decide(queued(e, "late", "python3 crunch.py", 1508, true, "label_max"), 3, 3, []int{3, 3}, head); r != "" {
		t.Fatalf("after 25 min: %q", r)
	}
	// a job that does not fit now still waits (for room, not for the head)
	if r := a.Decide(queued(e, "big2", "other", 5000, true, "declared"), 3, 4, []int{3, 3}, head); r == "" || strings.Contains(r, "拖慢") {
		t.Fatalf("5000 MB does not fit now: %q", r)
	}
	// a higher priority ahead still blocks (§16.3 item 2, unchanged)
	if r := a.Decide(queued(e, "p", "python3 crunch.py", 1000, true, "declared"), 3, 2, []int{1}, head); !strings.Contains(r, "優先") {
		t.Fatalf("priority: %q", r)
	}
}

// §16.3 item 5 only applies when ramroom's own jobs are not what the head
// waits for: a head that fits once a running ramroom job ends keeps the
// (a)/(b) rules and the 20-minute rule.
func TestB1FeasibleHeadStillProtected(t *testing.T) {
	logOf := testkit.CaptureLog(t)
	e := testkit.New(t)
	e.C.FloorMB = 4097
	e.F.Mem.AvailMB = 4097 + 1000
	e.Running("R", 3000, 3000, 3000, 0, nil) // no duration record: T unknown
	a := admitter(e)
	head := queued(e, "head", "big", 3500, true, "declared") // 1000 + 3000 >= 3500: fits once R ends
	r := a.Decide(head, 3, 1, nil, head)
	if r == "" || strings.Contains(r, "其他程式用緊") {
		t.Fatalf("feasible head: %q", r)
	}
	if r := a.Decide(queued(e, "x", "nodur", 600, true, "declared"), 3, 2, []int{3}, head); !strings.Contains(r, "拖慢") {
		t.Fatalf("600 MB would eat the head's share: %q", r)
	}
	if got := logOf("head_infeasible"); len(got) != 0 {
		t.Fatalf("no head_infeasible: %v", got)
	}
}

// §16.3 item 5 message when nothing smaller fits now either: the size is the
// one that fits once ramroom's jobs end; none at all = no size.
func TestB1InfeasibleShrink(t *testing.T) {
	e := testkit.New(t)
	e.C.FloorMB = 4097
	e.F.Mem.AvailMB = 4000 // below the floor: nothing fits now
	e.Running("R", 2000, 1000, 1000, 0, nil)
	a := admitter(e)
	head := queued(e, "head", "big", 6144, true, "declared") // 6144 + 4097 > 4000 + 1000
	r := a.Decide(head, 3, 1, nil, head)
	if !strings.Contains(r, "其他程式用緊") || !strings.Contains(r, "縮到 0.8 GB（--mem 0.8G）") { // 4000 + 1000 − 4097 = 903
		t.Fatalf("shrink to what fits once ramroom's jobs end: %q", r)
	}
	e.F.Mem.AvailMB = 3000 // 3000 + 1000 < 4097: no size fits at all
	r = a.Decide(head, 3, 1, nil, head)
	if !strings.Contains(r, "要等其他程式放位") || strings.Contains(r, "--mem") {
		t.Fatalf("no size: %q", r)
	}
}

// Front-end QA S3: the wait line says in plain words what the shared buffer
// is, and leaves the term out when it is 0.
func TestS3WaitLineWords(t *testing.T) {
	e := testkit.New(t)
	e.C.FloorMB = 4097
	e.F.Mem.AvailMB = 8000
	a := admitter(e)
	r := a.TryAdmit(job(6144, true))
	if r != "RAM 唔夠：可用 8000MB − 呢個 job 6144MB = 1856MB，要留 ≥4097MB" {
		t.Fatalf("no buffer term when nothing is reserved: %q", r)
	}
	msg.SetLang("en")
	defer msg.SetLang("yue")
	e.Running("R", 3000, 1000, 1000, 0, nil) // 2000 MB reserved, not used yet
	r = a.TryAdmit(job(6144, true))
	if want := "not enough RAM: 8000 MB free − 2000 MB reserved by running jobs, not used yet (shared buffer) − this job 6144 MB = -144 MB, must keep ≥4097 MB"; r != want {
		t.Fatalf("got  %q\nwant %q", r, want)
	}
}

// Front-end QA S4: the run time for backfill falls back like memory does:
// this whole command's runs, else the label's. Different labels stay apart.
func TestS4RunSecsFallback(t *testing.T) {
	logOf := testkit.CaptureLog(t)
	e, a, _ := cSetup(t, 600) // T = now + 600
	head := queued(e, "head", "big", 1843, true, "declared")
	// the label's longest run is an hour, this exact command's 60 s
	e.S.RecordRun(state.HistoryRec{Label: "python3 crunch.py", PeakMB: 900, Secs: 3600, Variant: "python3 crunch.py --big"})
	e.S.RecordRun(state.HistoryRec{Label: "python3 crunch.py", PeakMB: 900, Secs: 60, Variant: "python3 crunch.py"})
	j := queued(e, "v", "python3 crunch.py", 900, true, "variant")
	j.Variant = "python3 crunch.py"
	if r := a.Decide(j, 3, 2, []int{3}, head); r != "" {
		t.Fatalf("(a) with this command's 60 s: %q", r)
	}
	if got := logOf("run_secs"); len(got) == 0 || got[len(got)-1]["source"] != "variant" || got[len(got)-1]["secs"] != 60.0 {
		t.Fatalf("run_secs log: %v", got)
	}
	e.S.UnregisterRunning("v")
	// a command never run under this label: the label's times (an hour, too long)
	k := queued(e, "k", "python3 crunch.py", 900, true, "label_max")
	k.Variant = "python3 crunch.py --new"
	if r := a.Decide(k, 3, 2, []int{3}, head); !strings.Contains(r, "預計") || !strings.Contains(r, "完") {
		t.Fatalf("label times, ends after T: %q", r)
	}
	if secs, src := e.S.LongestSecs("python3 crunch.py", "python3 crunch.py --new"); secs != 3600 || src != "label" {
		t.Fatalf("label fallback: %v %q", secs, src)
	}
	// only label times recorded (no variants, e.g. an old learned.json): a plain run gets them
	e.S.RecordRun(state.HistoryRec{Label: "crunch", PeakMB: 900, Secs: 30})
	if secs, src := e.S.LongestSecs("crunch", "python3 crunch.py"); secs != 30 || src != "label" {
		t.Fatalf("old table: %v %q", secs, src)
	}
	// another label's times are not used
	if secs, src := e.S.LongestSecs("python3 other.py", "python3 crunch.py"); secs != 0 || src != "" {
		t.Fatalf("other label: %v %q", secs, src)
	}
}

// syncBuf is a bytes.Buffer safe for the waiting goroutine and the test.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// queueEnv: a real queue server on the test state dir's socket, free memory
// read from a file the test changes.
func queueEnv(t *testing.T) (*testkit.Env, *Admitter, func(mb int)) {
	e := testkit.New(t)
	e.C.FloorMB = 4097
	avail := filepath.Join(t.TempDir(), "avail")
	set := func(mb int) { os.WriteFile(avail, []byte(fmt.Sprint(mb)), 0o600) }
	set(4097 + 500)
	e.C.TestAvailableMB = "@" + avail
	a := admitter(e)
	q := queue.NewServer(a)
	if err := e.C.EnsureSocketDir(); err != nil { // as daemon.go does: a long state dir gets a short socket folder
		t.Fatal(err)
	}
	l, err := queue.Listen(e.C.SocketFile())
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	go q.Serve(l)
	go q.Loop(20*time.Millisecond, stop)
	t.Cleanup(func() { close(stop); l.Close(); q.Close(); e.C.RemoveSocketDir() })
	return e, a, set
}

func waitUntil(t *testing.T, what string, f func() bool) {
	t.Helper()
	for t0 := time.Now(); time.Since(t0) < 5*time.Second; time.Sleep(10 * time.Millisecond) {
		if f() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// Front-end QA N1 and B2 (the supervisor side): the --checkpoint reminder
// comes after the queue line, once per label a day; a detached supervisor
// hands "queued" (position, reason) to its parent at the first wait, and the
// started notice follows even when the wait was short.
func TestN1NoteAfterQueueLineOncePerDay(t *testing.T) {
	logOf := testkit.CaptureLog(t)
	e, a, setAvail := queueEnv(t)
	buf := &syncBuf{}
	r := &Runner{C: e.C, P: e.F, S: e.S, A: a, Stderr: buf, Env: func(string) string { return "" }}
	r.note, r.handoff = true, HandoffPath(e.C, "n1")
	j := &state.Job{ID: "n1", Label: "big", Owner: "agent", NeedMB: 1500, NeedKnown: true, NeedSource: "declared", Detached: true}
	done := make(chan int, 1)
	go func() { done <- r.waitAdmission(j, 3, -1, "") }()
	waitUntil(t, "handoff", func() bool { _, err := os.Stat(HandoffPath(e.C, "n1")); return err == nil })
	var h Handoff
	if !state.ReadJSON(HandoffPath(e.C, "n1"), &h) || h.State != "queued" || h.Pos != 1 || !strings.Contains(h.Reason, "RAM 唔夠") {
		t.Fatalf("handoff: %+v", h)
	}
	out := buf.String()
	q, n := strings.Index(out, "排緊隊（第 1 位）"), strings.Index(out, "提醒：呢個 job 冇 --checkpoint")
	if q < 0 || n < 0 || n < q {
		t.Fatalf("the note comes after the queue line:\n%s", out)
	}
	setAvail(4097 + 3000)
	if code := <-done; code != 0 {
		t.Fatalf("admitted: %d", code)
	}
	if strings.Count(buf.String(), "提醒") != 1 {
		t.Fatalf("one note per job:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), "而家開始") {
		t.Fatalf("started line after a queued notice:\n%s", buf.String())
	}
	if got := logOf("handoff"); len(got) != 1 || got[0]["state"] != "queued" { // started is not written again
		t.Fatalf("handoff log: %v", got)
	}
	e.S.UnregisterRunning("n1")

	// same label, same day, admitted at once: no note
	buf2 := &syncBuf{}
	r2 := &Runner{C: e.C, P: e.F, S: e.S, A: a, Stderr: buf2, Env: func(string) string { return "" }}
	r2.note, r2.handoff = true, HandoffPath(e.C, "n2")
	if code := r2.waitAdmission(&state.Job{ID: "n2", Label: "big", Owner: "agent", NeedMB: 1500, NeedKnown: true, NeedSource: "declared", Detached: true}, 3, -1, ""); code != 0 {
		t.Fatal(code)
	}
	if strings.Contains(buf2.String(), "提醒") {
		t.Fatalf("second time today: %s", buf2.String())
	}
	if h, ok := AwaitHandoff(HandoffPath(e.C, "n2"), time.Second); !ok || h.State != "started" {
		t.Fatalf("started handoff: %+v %v", h, ok)
	}
	if got := logOf("checkpoint_note_skipped"); len(got) != 1 || got[0]["label"] != "big" {
		t.Fatalf("skipped log: %v", got)
	}
	e.S.UnregisterRunning("n2")

	// the next day: once again, and only for that label
	e.Now = e.Now.Add(24 * time.Hour)
	buf3 := &syncBuf{}
	r3 := &Runner{C: e.C, P: e.F, S: e.S, A: a, Stderr: buf3, Env: func(string) string { return "" }}
	r3.note = true
	if code := r3.waitAdmission(&state.Job{ID: "n3", Label: "big", Owner: "agent", NeedMB: 1500, NeedKnown: true, NeedSource: "declared"}, 3, -1, ""); code != 0 {
		t.Fatal(code)
	}
	if !strings.Contains(buf3.String(), "提醒") {
		t.Fatalf("next day: %s", buf3.String())
	}
	if st := e.S.LabelStat("big"); st == nil || st.NoteDay != e.Now.Format("2006-01-02") || len(st.Peaks) != 0 {
		t.Fatalf("learned row: %+v", st)
	}
	if _, ok := e.S.LabelMaxMB("big"); ok {
		t.Fatal("a note-only row is not a memory record")
	}
}

// Front-end QA B2 and N3 (the --detach side): the line says queued with the
// position and reason, or started; it waits for status.json to list a queued job.
func TestB2DetachLine(t *testing.T) {
	e := testkit.New(t)
	msg.SetLang("en")
	defer msg.SetLang("yue")
	q := Handoff{State: "queued", Pos: 1, Reason: "not enough RAM: 8000 MB free − this job 6144 MB = 1856 MB, must keep ≥4097 MB"}
	line, code := DetachLine("abc", 150, "/l/abc.log", q, true, true)
	if code != 0 || line != "ramroom: job abc queued in background (#1): not enough RAM: 8000 MB free − this job 6144 MB = 1856 MB, must keep ≥4097 MB; you will get a notice when it starts. Supervisor pid 150; log /l/abc.log" {
		t.Fatalf("queued: %q", line)
	}
	if strings.Contains(line, "started") {
		t.Fatal("never 'started' while queued")
	}
	if line, _ := DetachLine("abc", 150, "/l/abc.log", q, true, false); !strings.Contains(line, "see `ramroom status` for when it starts") {
		t.Fatalf("no session: %q", line)
	}
	if line, _ := DetachLine("abc", 150, "/l/abc.log", Handoff{State: "started"}, true, true); line != "ramroom: job abc started in background (supervisor pid 150); log /l/abc.log" {
		t.Fatalf("started: %q", line)
	}
	if line, code := DetachLine("abc", 150, "/l/abc.log", Handoff{State: "ended", Code: ExitNoDaemon}, true, true); code != ExitNoDaemon || !strings.Contains(line, "ended before it started (exit 69)") {
		t.Fatalf("ended: %q %d", line, code)
	}
	if line, _ := DetachLine("abc", 150, "/l/abc.log", Handoff{}, false, true); !strings.Contains(line, "has not joined the queue yet") {
		t.Fatalf("timeout: %q", line)
	}
	msg.SetLang("yue")
	if line, _ := DetachLine("abc", 150, "/l/abc.log", q, true, true); !strings.Contains(line, "喺背景排緊隊（第 1 位）") || !strings.Contains(line, "開始嗰陣會通知你") {
		t.Fatalf("cantonese: %q", line)
	}

	// AwaitHandoff reads and removes the file; nothing there = timeout
	p := HandoffPath(e.C, "abc")
	if _, ok := AwaitHandoff(p, 100*time.Millisecond); ok {
		t.Fatal("no file yet")
	}
	go func() { time.Sleep(100 * time.Millisecond); state.WriteJSON(p, q) }()
	if h, ok := AwaitHandoff(p, 2*time.Second); !ok || h.Pos != 1 {
		t.Fatalf("handoff: %+v %v", h, ok)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("handoff file removed")
	}
	// AwaitStatus: waits until status.json lists the job
	state.WriteJSON(e.C.StatusFile(), map[string]any{"queue": []any{}, "jobs": []any{}})
	if AwaitStatus(e.C, "abc", 100*time.Millisecond) {
		t.Fatal("not listed yet")
	}
	go func() {
		time.Sleep(100 * time.Millisecond)
		state.WriteJSON(e.C.StatusFile(), map[string]any{"queue": []any{map[string]any{"id": "abc"}}})
	}()
	if !AwaitStatus(e.C, "abc", 2*time.Second) {
		t.Fatal("listed in the queue")
	}
}
