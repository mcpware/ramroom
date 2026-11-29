package runner

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/mcpware/ramroom/internal/msg"
	"github.com/mcpware/ramroom/internal/queue"
	"github.com/mcpware/ramroom/internal/state"
	"github.com/mcpware/ramroom/internal/testkit"
)

// §16.13 item 5 (first part): two running jobs each reserve 3 GB and use 1 GB;
// free memory is exactly floor + the largest single unspent reservation (2 GB)
// + the new job, so it starts at once, marked pooled (the old sum rule, 4 GB
// unspent, would have refused it). One MB less and it waits.
func TestPool16SharedBufferAdmitsPooled(t *testing.T) {
	e := testkit.New(t)
	logOf := testkit.CaptureLog(t)
	e.Running("A", 3072, 1024, 1024, time.Minute, nil)
	e.Running("B", 3072, 1024, 1024, time.Minute, nil)
	a := admitter(e)
	e.F.Mem.AvailMB = e.C.FloorMB + 2048 + 1024 // 7168
	j := job(1024, true)
	if why := a.TryAdmit(j); why != "" {
		t.Fatalf("must start on the shared buffer: %s", why)
	}
	if !j.Pooled || j.AdmitBufferMB != 2048 || j.AdmitUnspentMB != 4096 {
		t.Fatalf("pooled %v buffer %v unspent %v", j.Pooled, j.AdmitBufferMB, j.AdmitUnspentMB)
	}
	ev := logOf("pooled")
	if len(ev) != 1 || ev[0]["buffer_mb"] != 2048.0 || ev[0]["unspent_sum_mb"] != 4096.0 || ev[0]["buffer_job"] == "" {
		t.Fatalf("pooled log %v", ev)
	}
	e.F.Mem.AvailMB--
	j = job(1024, true)
	if why := a.TryAdmit(j); !strings.Contains(why, "可用 7167MB − 行緊嘅工作預留咗但未用嘅 2048MB（公共緩衝） − 呢個 job 1024MB") {
		t.Fatalf("one MB short must wait, naming the shared buffer: %q", why)
	}
}

// Not pooled when the old sum rule would have admitted it too.
func TestPool16NotPooledWhenSumFits(t *testing.T) {
	e := testkit.New(t)
	e.Running("A", 3072, 1024, 1024, time.Minute, nil)
	e.Running("B", 3072, 1024, 1024, time.Minute, nil)
	e.F.Mem.AvailMB = e.C.FloorMB + 4096 + 1024
	j := job(1024, true)
	if why := admitter(e).TryAdmit(j); why != "" || j.Pooled || j.AdmitBufferMB != 2048 {
		t.Fatalf("why %q pooled %v buffer %v", why, j.Pooled, j.AdmitBufferMB)
	}
}

// The buffer is the largest single unspent reservation; --checkpoint
// --restart jobs stay out of it (RELEASE_RESTARTABLE), a job over its
// reservation counts 0.
func TestPool16BufferMB(t *testing.T) {
	e := testkit.New(t)
	a := e.Running("a", 3072, 1024, 1024, time.Minute, nil)                                                       // 2048
	b := e.Running("b", 2048, 1500, 1500, time.Minute, nil)                                                       // 548
	r := e.Running("r", 8192, 100, 100, time.Minute, func(j *state.Job) { j.Checkpoint, j.Restart = true, true }) // left out
	o := e.Running("o", 1000, 3000, 3000, time.Minute, nil)                                                       // 0
	if got := e.S.BufferMB([]*state.Job{a, b, r, o}); got != 2048 {
		t.Fatalf("buffer %v", got)
	}
	if got := e.S.BufferHolder([]*state.Job{a, b, r, o}); got != "a" {
		t.Fatalf("holder %v", got)
	}
	if got := e.S.UnspentMB([]*state.Job{a, b, r, o}); got != 2048+548 {
		t.Fatalf("the old sum, kept for the log: %v", got)
	}
	if e.S.BufferMB(nil) != 0 {
		t.Fatal("no jobs, no buffer")
	}
}

// HeadPlan with the shared buffer: room now = free − buffer − floor; when A
// ends, free grows by what A uses and the buffer is B's alone.
func TestPool16HeadPlanBuffer(t *testing.T) {
	e := testkit.New(t)
	e.S.RecordRun(state.HistoryRec{Label: "label-A", PeakMB: 1000, Secs: 300})
	e.Running("A", 3072, 1024, 1024, time.Minute, nil)
	e.Running("B", 3072, 1024, 1024, time.Minute, nil)
	e.F.Mem.AvailMB = 7168
	head := &state.Job{ID: "h", Label: "h", NeedMB: 2048, NeedKnown: true}
	p := admitter(e).HeadPlan(head)
	now := float64(e.Now.UnixNano()) / 1e9
	if p.Room != 7168-2048-4096 || !p.Known || math.Abs(p.T-(now+240)) > 1 || p.By != "label-A" || p.FreeAtT != 7168+1024-2048-4096 {
		t.Fatalf("plan %+v", p)
	}
	head.NeedMB = 4096 // more than A's end gives; B has no record: unknown, FreeAtT = every job ended
	p = admitter(e).HeadPlan(head)
	if p.Known || p.FreeAtT != 7168+2048-4096 {
		t.Fatalf("plan %+v", p)
	}
}

// §16.11 follow-up: in process-group mode a SIGKILL ramroom did not send is an
// OOM kill; memory.events, when readable, must confirm it.
func TestPool16PgroupOOM(t *testing.T) {
	cases := []struct {
		rc            int
		ours          bool
		before, after int
		bOK, aOK, oom bool
		why           string
	}{
		{137, false, 3, 4, true, true, true, "sigkill_oom_kill_grew"},
		{137, false, 3, 3, true, true, false, "sigkill_oom_kill_same"},
		{137, false, 0, 0, false, false, true, "sigkill_events_unreadable"},
		{137, true, 3, 4, true, true, false, "sigkill_by_ramroom"},
		{143, false, 3, 4, true, true, false, ""},
		{0, false, 0, 0, false, false, false, ""},
	}
	for _, c := range cases {
		oom, why := PgroupOOM(c.rc, c.ours, c.before, c.bOK, c.after, c.aOK)
		if oom != c.oom || why != c.why {
			t.Errorf("%+v: got %v %q", c, oom, why)
		}
	}
}

// §16.13 item 3: the table a waiting job is shown, and the "you can" line.
func TestPool16WaitTable(t *testing.T) {
	msg.SetLang("yue")
	if WaitTable(nil) != "" || WaitTable(&queue.Table{}) != "" {
		t.Fatal("no rows, no table")
	}
	eta := float64(time.Date(2026, 11, 28, 14, 5, 0, 0, time.Local).Unix())
	out := WaitTable(&queue.Table{ETA: eta, Rows: []queue.TableRow{
		{ID: "3fa9c10a12", Owner: "claude-x", Label: "backtest.py", ReservedMB: 6144, CurMB: 2355, PeakMB: 3174, Trend: "flat", OverMB: 2970},
		{ID: "77aa", Owner: "codex-1", Label: "train.py", ReservedMB: 2048, CurMB: 1900, PeakMB: 2000, Trend: "rising", OverMB: 48},
	}})
	for _, want := range []string{"3fa9c10a12", "claude-x", "6.0G", "2.3G", "3.1G", "平穩", "2.9G", "升緊",
		"ramroom reserve <id> <大小> --why", "--mem", "預計 14:05"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if strings.Index(out, "3fa9c10a12") > strings.Index(out, "77aa") {
		t.Error("rows keep the daemon's order (most over-reserved first)")
	}
	if out := WaitTable(&queue.Table{Rows: []queue.TableRow{{ID: "x"}}}); !strings.Contains(out, "幾時有位未知") {
		t.Errorf("no ETA: %s", out)
	}
}
