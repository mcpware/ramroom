//go:build linux || darwin

package plat

import "testing"

func TestTrackerMembers(t *testing.T) {
	tr := newPGTracker()
	h := Handle{Mode: "pgroup", PID: 100, PGID: 100, Start: 5}
	procs := []Proc{
		{PID: 100, PPID: 1, PGID: 100, Start: 5},
		{PID: 101, PPID: 100, PGID: 100, Start: 6},
		{PID: 102, PPID: 101, PGID: 102, Start: 7}, // left the group (setsid), still a descendant
		{PID: 0, PPID: 0, PGID: 0, Start: 0},       // kernel thread-like entries
		{PID: 2, PPID: 0, PGID: 0, Start: 0},
	}
	if got := tr.members(procs, h); len(got) != 3 {
		t.Fatalf("members = %v", got)
	}
	// QA #3: an unfilled handle matches nothing (not the pgid-0 kernel threads)
	if got := tr.members(procs, Handle{}); len(got) != 0 {
		t.Fatalf("empty handle matched %v", got)
	}
	// QA #9: the leader exits and 102 is re-parented to init: still the job's
	procs = []Proc{{PID: 101, PPID: 1, PGID: 100, Start: 6}, {PID: 102, PPID: 1, PGID: 102, Start: 7}}
	if got := tr.members(procs, h); len(got) != 2 {
		t.Fatalf("after re-parenting: %v", got)
	}
	// QA #7: everything ended and pid 100 now belongs to another program
	procs = []Proc{{PID: 100, PPID: 1, PGID: 100, Start: 999}, {PID: 300, PPID: 100, PGID: 100, Start: 1000}}
	if got := tr.members(procs, h); len(got) != 0 {
		t.Fatalf("reused pgid matched %v", got)
	}
	// a seen pid reused by another program is not a member either
	tr2 := newPGTracker()
	tr2.members([]Proc{{PID: 100, PPID: 1, PGID: 100, Start: 5}, {PID: 102, PPID: 100, PGID: 102, Start: 7}}, h)
	if got := tr2.members([]Proc{{PID: 101, PPID: 1, PGID: 100, Start: 6}, {PID: 102, PPID: 1, PGID: 102, Start: 50}}, h); len(got) != 1 {
		t.Fatalf("reused member pid: %v", got)
	}
}
