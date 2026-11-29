package queue

import (
	"sync"
	"testing"
	"time"

	"github.com/mcpware/ramroom/internal/state"
)

// infeasibleDecider: jobs needing more than `cap` can never start (other programs
// hold the rest); the head (pos 1) starts if it fits `room`; anyone else only if
// nobody ahead has a higher priority (like prioBlocker) and it fits.
type infeasibleDecider struct {
	mu        sync.Mutex
	room, cap float64
	heads     map[string]string // job -> head it was judged against
	admitted  []string
}

func (f *infeasibleDecider) HeadInfeasible(j *state.Job) bool { return j.NeedMB > f.cap }

func (f *infeasibleDecider) Decide(j *state.Job, prio, pos int, ahead []int, head *state.Job) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.heads[j.ID] = head.ID
	for _, p := range ahead {
		if p < prio {
			return "a higher-priority job is ahead"
		}
	}
	if pos != 1 {
		return "others are ahead"
	}
	if j.NeedMB > f.room {
		return "not enough RAM"
	}
	return ""
}

func (f *infeasibleDecider) Admitted(j *state.Job) error {
	f.mu.Lock()
	f.admitted = append(f.admitted, j.ID)
	f.room -= j.NeedMB
	f.mu.Unlock()
	return nil
}

// §16.3 item 5 at the queue: a person's job that can never start (needs more than
// ramroom could ever free) does not block agent jobs behind it, by position or by
// its higher priority; the next job that can fit becomes the head that others are
// judged against.
func TestInfeasibleHeadSkippedByQueue(t *testing.T) {
	d := &infeasibleDecider{room: 1000, cap: 3000, heads: map[string]string{}}
	s, sock, stop := startServer(t, d)
	defer stop()
	out := make(chan result, 3)
	now := float64(time.Now().UnixNano()) / 1e9
	go join(t, sock, "human-6g", 6000, 1, now, out) // a person's job (prio 1), never fits
	waitLen(t, s, 1)
	go join(t, sock, "agent-2g", 2000, 3, now+1, out) // could fit later, not now
	waitLen(t, s, 2)
	go join(t, sock, "agent-1g", 800, 3, now+2, out) // fits now, but must not jump agent-2g by position
	waitLen(t, s, 3)
	time.Sleep(100 * time.Millisecond)
	d.mu.Lock()
	if len(d.admitted) != 0 {
		d.mu.Unlock()
		t.Fatalf("agent-1g may not jump agent-2g (the new head): %v", d.admitted)
	}
	if d.heads["agent-1g"] != "agent-2g" {
		d.mu.Unlock()
		t.Fatalf("agent-1g judged against %q, want agent-2g", d.heads["agent-1g"])
	}
	d.room = 2000 // agent-2g fits now: as the head it starts, not blocked by the person's prio 1
	d.mu.Unlock()
	select {
	case r := <-out:
		if r.id != "agent-2g" || r.err != nil {
			t.Fatalf("first admitted: %+v", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("agent-2g never started behind an infeasible person's job")
	}
}
