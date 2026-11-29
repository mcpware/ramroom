package queue

import (
	"testing"
	"time"

	"github.com/mcpware/ramroom/internal/state"
)

type refuse struct{}

func (refuse) Decide(*state.Job, int, int, []int, *state.Job) string { return "not enough RAM" }
func (refuse) Admitted(*state.Job) error                             { return nil }

// drain returns the tables sent to e since the last call.
func drain(e *Entry) []*Table {
	var out []*Table
	for {
		select {
		case m := <-e.out:
			if m.Table != nil {
				out = append(out, m.Table)
			}
		default:
			return out
		}
	}
}

// spec-ramd-go §16.13 item 3: the table comes with the first wait, then only
// after a material change (a job ended or came, a number moved ≥ 0.5 GB), at
// most once a minute; the ETA is the daemon's for this job.
func TestTableTiming(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := NewServer(refuse{})
	s.Now = func() time.Time { return now }
	rows := []TableRow{{ID: "a", OverMB: 3000}, {ID: "b", OverMB: 100}}
	calls := 0
	s.Rows = func() []TableRow { calls++; return append([]TableRow(nil), rows...) }
	s.ETA = func(j *state.Job, pos int) float64 { return float64(pos) }
	e := &Entry{Job: &state.Job{ID: "w"}, Prio: 3, QueuedAt: 1}
	e2 := &Entry{Job: &state.Job{ID: "w2"}, Prio: 3, QueuedAt: 2}
	s.Add(e)
	s.Add(e2)
	s.Evaluate()
	if got := drain(e); len(got) != 1 || len(got[0].Rows) != 2 || got[0].ETA != 1 {
		t.Fatalf("first wait: %+v", got)
	}
	if got := drain(e2); len(got) != 1 || got[0].ETA != 2 {
		t.Fatalf("second in line: %+v", got)
	}
	if calls != 1 {
		t.Fatalf("rows are worked out once per round, not per job: %d", calls)
	}
	now = now.Add(10 * time.Second)
	rows[0].OverMB = 1000 // a big change, but within the minute
	s.Evaluate()
	if got := drain(e); len(got) != 0 {
		t.Fatalf("at most once a minute: %+v", got)
	}
	now = now.Add(time.Minute)
	rows[0].OverMB = 3000 - 400 // back near the numbers last shown: < 0.5 GB from them
	s.Evaluate()
	if got := drain(e); len(got) != 0 {
		t.Fatalf("no material change: %+v", got)
	}
	rows[0].OverMB = 3000 - 600
	s.Evaluate()
	if got := drain(e); len(got) != 1 || got[0].Rows[0].OverMB != 2400 {
		t.Fatalf("≥ 0.5 GB change: %+v", got)
	}
	now = now.Add(time.Minute)
	rows = rows[:1] // b ended
	s.Evaluate()
	if got := drain(e); len(got) != 1 || len(got[0].Rows) != 1 {
		t.Fatalf("a job ended: %+v", got)
	}
	// no running jobs: no table (nothing to lower), and the first one still comes later
	s2 := NewServer(refuse{})
	s2.Now = s.Now
	var none []TableRow
	s2.Rows = func() []TableRow { return none }
	e3 := &Entry{Job: &state.Job{ID: "w3"}, Prio: 3, QueuedAt: 1}
	s2.Add(e3)
	s2.Evaluate()
	if got := drain(e3); len(got) != 0 {
		t.Fatalf("empty table sent: %+v", got)
	}
	none = []TableRow{{ID: "z"}}
	s2.Evaluate()
	if got := drain(e3); len(got) != 1 {
		t.Fatalf("first table once a job runs: %+v", got)
	}
}
