package daemon

import (
	"testing"
	"time"

	"github.com/mcpware/ramroom/internal/queue"
	"github.com/mcpware/ramroom/internal/state"
	"github.com/mcpware/ramroom/internal/testkit"
)

// Front-end QA N3: status.json shows a job that just queued at the next
// tick, not only at the next housekeep (every 30 s).
func TestN3StatusShowsQueueAtOnce(t *testing.T) {
	logOf := testkit.CaptureLog(t)
	e := testkit.New(t)
	e.F.Mem.AvailMB = e.C.FloorMB + 100
	d := newD(e)
	d.Tick() // first housekeep
	var st Status
	if !state.ReadJSON(e.C.StatusFile(), &st) || len(st.Queue) != 0 {
		t.Fatalf("empty queue first: %+v", st.Queue)
	}
	j := &state.Job{ID: "q1", Label: "big", Owner: "agent", NeedMB: 3000, NeedKnown: true, Prio: 3}
	d.Q.Add(&queue.Entry{Job: j, Prio: 3, QueuedAt: float64(e.Now.UnixNano()) / 1e9})
	d.Q.Evaluate()
	e.Now = e.Now.Add(time.Second) // well before the next housekeep
	d.Tick()
	st = Status{}
	if !state.ReadJSON(e.C.StatusFile(), &st) || len(st.Queue) != 1 || st.Queue[0]["id"] != "q1" {
		t.Fatalf("queued job in status.json at the next tick: %+v", st.Queue)
	}
	if got := logOf("status_refresh"); len(got) != 1 || got[0]["queued"] != 1.0 {
		t.Fatalf("status_refresh log: %v", got)
	}
	// nothing changed: no rewrite
	e.Now = e.Now.Add(time.Second)
	d.Tick()
	if got := logOf("status_refresh"); len(got) != 1 {
		t.Fatalf("no change, no rewrite: %v", got)
	}
}
