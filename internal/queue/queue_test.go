package queue

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/mcpware/ramroom/internal/state"
)

// shortTempDir is a temp folder short enough for a Unix socket path; a long
// $TMPDIR (macOS /var/folders/...) plus the test name passes 104 bytes.
func shortTempDir(t *testing.T) string {
	base := "/tmp"
	if runtime.GOOS == "windows" {
		base = os.TempDir()
	}
	dir, err := os.MkdirTemp(base, "rr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// fakeDecider admits the head while free room lasts; others wait.
type fakeDecider struct {
	mu       sync.Mutex
	room     float64
	admitted []string
}

func (f *fakeDecider) Decide(j *state.Job, prio, pos int, ahead []int, head *state.Job) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if pos != 1 {
		return "others are ahead"
	}
	if j.NeedMB > f.room {
		return fmt.Sprintf("not enough RAM (%v free)", f.room)
	}
	return ""
}

func (f *fakeDecider) Admitted(j *state.Job) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.room -= j.NeedMB
	f.admitted = append(f.admitted, j.ID)
	return nil
}

func (f *fakeDecider) setRoom(r float64) { f.mu.Lock(); f.room = r; f.mu.Unlock() }

func startServer(t *testing.T, d Decider) (*Server, string, func()) {
	sock := filepath.Join(shortTempDir(t), "q.sock")
	l, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer(d)
	stop := make(chan struct{})
	go s.Serve(l)
	go s.Loop(20*time.Millisecond, stop)
	return s, sock, func() { close(stop); l.Close(); s.Close() }
}

type result struct {
	id  string
	err error
	at  time.Time
}

func join(t *testing.T, sock string, id string, need float64, prio int, queuedAt float64, out chan<- result) {
	c, err := Dial(sock, time.Second)
	if err != nil {
		out <- result{id, err, time.Now()}
		return
	}
	_, err = Join(c, &state.Job{ID: id, NeedMB: need}, prio, queuedAt, "", time.Now().Add(5*time.Second), nil)
	out <- result{id, err, time.Now()}
}

func waitLen(t *testing.T, s *Server, n int) {
	deadline := time.Now().Add(3 * time.Second)
	for len(s.Snapshot()) != n {
		if time.Now().After(deadline) {
			t.Fatalf("queue length %d, want %d", len(s.Snapshot()), n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Ten clients at once: admitted strictly in (priority, arrival) order, and
// never two on the same free memory.
func TestOrderAndNoDoubleAdmit(t *testing.T) {
	d := &fakeDecider{room: 0}
	s, sock, stop := startServer(t, d)
	defer stop()
	out := make(chan result, 10)
	for i := 0; i < 10; i++ {
		prio := 3
		if i == 7 {
			prio = 1 // a person's job jumps the agents
		}
		go join(t, sock, fmt.Sprintf("j%d", i), 100, prio, float64(1000+i), out)
	}
	waitLen(t, s, 10)
	d.setRoom(1000) // room for all ten, one by one
	for i := 0; i < 10; i++ {
		if r := <-out; r.err != nil {
			t.Fatalf("%s: %v", r.id, r.err)
		}
	}
	want := []string{"j7", "j0", "j1", "j2", "j3", "j4", "j5", "j6", "j8", "j9"}
	if fmt.Sprint(d.admitted) != fmt.Sprint(want) {
		t.Fatalf("order %v, want %v", d.admitted, want)
	}
	if d.room != 0 {
		t.Fatalf("room left %v: something was admitted twice", d.room)
	}
}

// A client that goes away leaves the queue at once; the next one moves up.
func TestClientGoneLeavesQueue(t *testing.T) {
	d := &fakeDecider{}
	s, sock, stop := startServer(t, d)
	defer stop()
	c, _ := Dial(sock, time.Second)
	go Join(c, &state.Job{ID: "first", NeedMB: 100}, 3, 1, "", time.Time{}, nil)
	out := make(chan result, 1)
	time.Sleep(50 * time.Millisecond)
	go join(t, sock, "second", 100, 3, 2, out)
	waitLen(t, s, 2)
	c.Close()
	waitLen(t, s, 1)
	if got := s.Snapshot()[0].Job.ID; got != "second" {
		t.Fatalf("head is %s", got)
	}
	deadline := time.Now().Add(2 * time.Second)
	for s.Snapshot()[0].Pos != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("second did not move up: pos %d", s.Snapshot()[0].Pos)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// The daemon restarts: clients join a new server with their old queued_at
// and keep their order.
func TestRestartKeepsOrder(t *testing.T) {
	d1 := &fakeDecider{}
	s1, sock, stop1 := startServer(t, d1)
	errs := make(chan error, 3)
	ids := []string{"a", "b", "c"}
	for i, id := range ids {
		go func(id string, qa float64) {
			for {
				c, err := Dial(sock, 200*time.Millisecond)
				if err != nil {
					time.Sleep(20 * time.Millisecond)
					continue
				}
				_, err = Join(c, &state.Job{ID: id, NeedMB: 100}, 3, qa, "", time.Now().Add(5*time.Second), nil)
				if err == ErrLost {
					continue
				}
				errs <- err
				return
			}
		}(id, float64(10-i)) // c arrived first, then b, then a
	}
	waitLen(t, s1, 3)
	stop1() // the daemon dies
	time.Sleep(50 * time.Millisecond)
	d2 := &fakeDecider{}
	l, err := Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	s2 := NewServer(d2)
	stop2 := make(chan struct{})
	go s2.Serve(l)
	go s2.Loop(20*time.Millisecond, stop2)
	defer func() { close(stop2); l.Close(); s2.Close() }()
	waitLen(t, s2, 3)
	d2.setRoom(300)
	for range ids {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if fmt.Sprint(d2.admitted) != "[c b a]" {
		t.Fatalf("order after restart %v", d2.admitted)
	}
}

func TestDeadline(t *testing.T) {
	d := &fakeDecider{}
	s, sock, stop := startServer(t, d)
	defer stop()
	c, _ := Dial(sock, time.Second)
	_, err := Join(c, &state.Job{ID: "x", NeedMB: 1}, 3, 1, "", time.Now().Add(150*time.Millisecond), nil)
	if err != ErrTimeout {
		t.Fatalf("err %v", err)
	}
	waitLen(t, s, 0)
}

var _ net.Listener

func entry(id string, prio int, qa float64) *Entry {
	return &Entry{Job: &state.Job{ID: id, Label: id, Owner: "agent", OwnerSession: "S-" + id}, Prio: prio, QueuedAt: qa}
}

func order(s *Server) string {
	var ids []string
	for _, e := range s.Snapshot() {
		ids = append(ids, e.Job.ID)
	}
	return fmt.Sprint(ids)
}

// §12.4: person's bump > AI urgent > priority > arrival; last bump first;
// unbump clears urgent too; jumped jobs are told.
func TestUrgentAndBumpOrder(t *testing.T) {
	s := NewServer(&fakeDecider{})
	var told []string
	s.Notify = func(e *Entry, kind, text string) { told = append(told, e.Job.ID+":"+kind) }
	s.Add(entry("a", 3, 1))
	s.Add(entry("b", 3, 2))
	s.Add(entry("h", 1, 3)) // a person's job: priority 1
	if got := order(s); got != "[h a b]" {
		t.Fatalf("plain order %s", got)
	}
	u := entry("u", 3, 4)
	u.Urgent = "user waiting for results"
	s.Add(u)
	if got := order(s); got != "[u h a b]" {
		t.Fatalf("urgent order %s", got)
	}
	if fmt.Sprint(told) != "[h:overtaken a:overtaken b:overtaken]" {
		t.Fatalf("told %v", told)
	}
	told = nil
	s.Bump("b", true)
	if got := order(s); got != "[b u h a]" {
		t.Fatalf("after bump b %s", got)
	}
	if fmt.Sprint(told) != "[u:overtaken h:overtaken a:overtaken b:bumped]" {
		t.Fatalf("told %v", told)
	}
	time.Sleep(time.Millisecond)
	s.Bump("a", true)
	if got := order(s); got != "[a b u h]" {
		t.Fatalf("last bumped first: %s", got)
	}
	s.Bump("u", false) // a person's decision clears the AI's urgent mark
	if got := order(s); got != "[a b h u]" {
		t.Fatalf("after unbump u %s", got)
	}
	if _, ok := s.Bump("nope", true); ok {
		t.Fatal("bumped a job that is not waiting")
	}
}

// §12.4: backfill may not pass a bumped or urgent job.
func TestEffPrio(t *testing.T) {
	e := entry("x", 3, 1)
	if EffPrio(e) != 3 {
		t.Fatal()
	}
	e.Urgent = "why"
	if EffPrio(e) != -1 {
		t.Fatal()
	}
	e.BumpedAt = 1
	if EffPrio(e) != -2 {
		t.Fatal()
	}
}

// §12.4: one urgent job per session at a time; a daily cap.
func TestUrgentLimits(t *testing.T) {
	s := NewServer(&fakeDecider{})
	s.UrgentPerDay = 2
	mk := func(id string) *Entry {
		e := entry(id, 3, 1)
		e.Job.OwnerSession = "S1"
		return e
	}
	e1 := mk("u1")
	if why := s.allowUrgent(e1); why != "" {
		t.Fatal(why)
	}
	e1.Urgent = "x"
	s.Add(e1)
	if why := s.allowUrgent(mk("u2")); why == "" {
		t.Fatal("second urgent while the first waits")
	}
	s.Remove(e1)
	if why := s.allowUrgent(mk("u3")); why != "" {
		t.Fatal(why)
	}
	if why := s.allowUrgent(mk("u4")); why == "" {
		t.Fatal("over the daily cap")
	}
}
