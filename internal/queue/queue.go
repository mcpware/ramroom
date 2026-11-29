// Package queue is the admission queue held in the daemon's memory
// (spec-ramd-go §13.2). Each waiting `ramroom run` keeps one connection to the
// daemon's local socket: it sends "join", gets "wait" updates (position and
// why), and finally "go". The connection is the proof the client is still
// there: when it closes, the entry is gone. Nothing about the queue is written
// to disk. If the daemon restarts, every client joins again with its original
// queued_at and priority, so the order is rebuilt as it was.
package queue

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mcpware/ramroom/internal/logx"
	"github.com/mcpware/ramroom/internal/state"
)

// Msg is one line of the protocol (JSON lines in both directions).
type Msg struct {
	Op       string     `json:"op"` // client: join; daemon: wait, go
	Job      *state.Job `json:"job,omitempty"`
	Prio     int        `json:"prio"`
	QueuedAt float64    `json:"queued_at,omitempty"`
	Pos      int        `json:"pos,omitempty"`
	Reason   string     `json:"reason,omitempty"`
	Urgent   string     `json:"urgent,omitempty"` // join: AI marks the job urgent, with why (§12.4)
	ID       string     `json:"id,omitempty"`     // bump / unbump / control ops: the job
	Arg      string     `json:"arg,omitempty"`    // control ops
	OK       bool       `json:"ok,omitempty"`     // replies
	Text     string     `json:"text,omitempty"`   // replies
	Data     any        `json:"data,omitempty"`   // replies
	Table    *Table     `json:"table,omitempty"`  // wait: the running jobs, when shown (§16.13 item 3)
}

// TableRow is one running job in the table a waiting job is shown
// (spec-ramd-go §16.13 item 3).
type TableRow struct {
	ID         string  `json:"id"`
	Owner      string  `json:"owner"`
	Label      string  `json:"label"`
	ReservedMB float64 `json:"reserved_mb"`
	CurMB      float64 `json:"cur_mb"`
	PeakMB     float64 `json:"peak_mb"` // highest in the last 10 minutes
	Trend      string  `json:"trend"`   // "flat" or "rising" over the last 3 minutes
	OverMB     float64 `json:"over_reserved_mb"`
}

// Table is the running jobs most over-reserved first (at most TableRows) and
// when the waiting job is expected to start (0 = not known).
type Table struct {
	Rows []TableRow `json:"rows"`
	ETA  float64    `json:"eta,omitempty"`
}

// Wait-table timing (spec-ramd-go §16.13 item 3): shown at the first wait,
// then only after a material change, at most once a minute.
const (
	TableRows     = 5
	TableEvery    = time.Minute
	TableChangeMB = 512
)

// tableChanged: a job came or went, or one of its numbers moved by
// TableChangeMB or more.
func tableChanged(old, cur []TableRow) bool {
	if len(old) != len(cur) {
		return true
	}
	byID := map[string]TableRow{}
	for _, r := range old {
		byID[r.ID] = r
	}
	abs := func(x float64) float64 {
		if x < 0 {
			return -x
		}
		return x
	}
	for _, r := range cur {
		o, ok := byID[r.ID]
		if !ok {
			return true
		}
		if abs(o.OverMB-r.OverMB) >= TableChangeMB || abs(o.ReservedMB-r.ReservedMB) >= TableChangeMB ||
			abs(o.CurMB-r.CurMB) >= TableChangeMB || abs(o.PeakMB-r.PeakMB) >= TableChangeMB {
			return true
		}
	}
	return false
}

// Decider decides admission (runner.Admitter). Decide gets the 1-based
// position among those still waiting, the priorities of everyone ahead and
// the head (the first job still waiting; j itself at position 1, spec-ramd-go
// §16.3); "" means the job may start now. Admitted records the job as running before
// the client is told, so the next decision already counts it.
type Decider interface {
	Decide(j *state.Job, prio, pos int, aheadPrios []int, head *state.Job) string
	Admitted(j *state.Job) error
}

// Entry is one waiting job.
type Entry struct {
	Job      *state.Job
	Prio     int
	QueuedAt float64
	Urgent   string  // an AI marked it urgent: why (§12.4)
	BumpedAt float64 // a person moved it to the front (§12.4); latest first
	Pos      int
	Reason   string
	out      chan Msg
	gone     bool
	// the last wait table sent (§16.13 item 3)
	tableRows []TableRow
	tableAt   time.Time
}

// Server is the queue.
type Server struct {
	D       Decider
	Now     func() time.Time
	mu      sync.Mutex
	entries map[*Entry]bool
	conns   map[net.Conn]bool
	kick    chan struct{}
	// Notify tells a waiting job's session something (another job jumped
	// ahead of it). Control answers the ops that are not about the queue
	// (reserve, progress, note, say, inbox: spec-ramd-go §12, §14).
	Notify  func(e *Entry, kind, text string)
	Control func(m Msg) Msg
	// Rows gives the running jobs for the wait table, most over-reserved
	// first, at most TableRows; ETA when a waiting job is expected to start
	// (0 = not known). nil = no table (spec-ramd-go §16.13 item 3).
	Rows func() []TableRow
	ETA  func(j *state.Job, pos int) float64
	// urgent limits (§12.4): one urgent job per session at a time, UrgentPerDay a day
	UrgentPerDay int
	urgentDay    map[string][]float64
	// changed: a job joined, left or was admitted since TakeChanged was last
	// called (the daemon then rewrites status.json: front-end QA N3)
	changed bool
}

// TakeChanged reports whether the queue changed since the last call.
func (s *Server) TakeChanged() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.changed
	s.changed = false
	return c
}

// NewServer returns an empty queue.
func NewServer(d Decider) *Server {
	return &Server{D: d, Now: time.Now, entries: map[*Entry]bool{}, conns: map[net.Conn]bool{}, kick: make(chan struct{}, 1),
		UrgentPerDay: 10, urgentDay: map[string][]float64{}}
}

// class: 0 bumped by a person, 1 marked urgent by an AI, 2 everyone else
// (spec-ramd-go §12.4: 人手置頂 > AI 標急 > 原有優先級 > 先到先得).
func class(e *Entry) int {
	switch {
	case e.BumpedAt > 0:
		return 0
	case e.Urgent != "":
		return 1
	}
	return 2
}

// EffPrio is the priority backfill compares (spec-ramd §3.4b): nobody may
// backfill past a bumped or urgent job.
func EffPrio(e *Entry) int {
	switch class(e) {
	case 0:
		return -2
	case 1:
		return -1
	}
	return e.Prio
}

func less(a, b *Entry) bool {
	if ca, cb := class(a), class(b); ca != cb {
		return ca < cb
	}
	if a.BumpedAt != b.BumpedAt {
		return a.BumpedAt > b.BumpedAt // the last one a person bumped goes first
	}
	if a.Prio != b.Prio {
		return a.Prio < b.Prio
	}
	if a.QueuedAt != b.QueuedAt {
		return a.QueuedAt < b.QueuedAt
	}
	return a.Job.ID < b.Job.ID
}

func (s *Server) sortedLocked() []*Entry {
	l := make([]*Entry, 0, len(s.entries))
	for e := range s.entries {
		l = append(l, e)
	}
	sort.Slice(l, func(i, j int) bool { return less(l[i], l[j]) })
	return l
}

// Snapshot returns copies of the waiting entries in admission order.
func (s *Server) Snapshot() []Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Entry
	for _, e := range s.sortedLocked() {
		c := *e
		jc := *e.Job
		c.Job, c.out = &jc, nil
		out = append(out, c)
	}
	return out
}

// Kick asks for a decision round soon (a join, a leave, a job ended).
func (s *Server) Kick() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// Add puts e in the queue (used by the connection handler and tests).
func (s *Server) Add(e *Entry) {
	if e.out == nil {
		e.out = make(chan Msg, 16)
	}
	s.mu.Lock()
	for o := range s.entries { // the same job joining again (its old connection not noticed yet)
		if o.Job.ID == e.Job.ID {
			delete(s.entries, o)
		}
	}
	s.entries[e] = true
	s.changed = true
	if class(e) < 2 {
		plain := *e
		plain.BumpedAt, plain.Urgent = 0, ""
		s.notifyOvertakenLocked(e, plain)
	}
	s.mu.Unlock()
	s.Kick()
}

// notifyOvertakenLocked tells every waiting job that e now stands in front
// of but would not have without its bump/urgent mark (spec-ramd-go §12.4:
// 被插嘅對話收到通知).
// plain is e as it stood before the mark was added.
func (s *Server) notifyOvertakenLocked(e *Entry, plain Entry) {
	for _, o := range s.sortedLocked() {
		if o == e || !less(e, o) || less(&plain, o) {
			continue
		}
		who, why := e.Job.Owner, e.Urgent
		if e.BumpedAt > 0 {
			who, why = "a person", "moved to the front by a person"
		}
		logx.Event("queue_overtaken", logx.F{"job": o.Job.ID, "by": e.Job.ID, "why": why})
		if s.Notify != nil {
			s.Notify(o, "overtaken", fmt.Sprintf("%s (%s) went ahead of this job in the queue: %s", e.Job.Label, who, why))
		}
	}
}

func sessionKey(j *state.Job) string {
	if j.OwnerSession != "" {
		return j.OwnerSession
	}
	return j.Owner
}

// allowUrgent: one urgent job per session at a time, UrgentPerDay a day
// (§12.4; judgment). "" = allowed; otherwise why it queues as normal.
func (s *Server) allowUrgent(e *Entry) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := sessionKey(e.Job)
	for o := range s.entries {
		if o.Urgent != "" && sessionKey(o.Job) == key && o.Job.ID != e.Job.ID {
			return "this session already has an urgent job waiting (" + o.Job.Label + "); queued as normal"
		}
	}
	now := float64(s.Now().UnixNano()) / 1e9
	var keep []float64
	for _, t := range s.urgentDay[key] {
		if now-t < 86400 {
			keep = append(keep, t)
		}
	}
	if len(keep) >= s.UrgentPerDay {
		s.urgentDay[key] = keep
		return fmt.Sprintf("this session marked %d jobs urgent in the last 24 hours (limit %d); queued as normal", len(keep), s.UrgentPerDay)
	}
	s.urgentDay[key] = append(keep, now)
	logx.Event("urgent", logx.F{"job": e.Job.ID, "label": e.Job.Label, "owner": e.Job.Owner})
	return ""
}

// Bump moves a waiting job to the front (on) or back to normal (off; also
// clears an AI's urgent mark: a person's decision wins). spec-ramd-go §12.4.
func (s *Server) Bump(id string, on bool) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var e *Entry
	for o := range s.entries {
		if o.Job.ID == id || strings.HasPrefix(o.Job.ID, id) && len(id) >= 4 {
			e = o
			break
		}
	}
	if e == nil {
		return "no waiting job " + id, false
	}
	if on {
		plain := *e
		e.BumpedAt = float64(s.Now().UnixNano()) / 1e9
		s.notifyOvertakenLocked(e, plain)
	} else {
		e.BumpedAt, e.Urgent = 0, ""
	}
	logx.Event("bump", logx.F{"job": e.Job.ID, "label": e.Job.Label, "on": on})
	if s.Notify != nil {
		if on {
			s.Notify(e, "bumped", "a person moved this job to the front of the queue")
		} else {
			s.Notify(e, "unbumped", "a person put this job back in normal order")
		}
	}
	go s.Kick()
	return e.Job.Label, true
}

func (s *Server) op(m Msg) Msg {
	switch m.Op {
	case "bump", "unbump":
		label, ok := s.Bump(m.ID, m.Op == "bump")
		return Msg{Op: "reply", OK: ok, Text: label}
	}
	if s.Control != nil {
		return s.Control(m)
	}
	return Msg{Op: "reply", Text: "unknown op " + m.Op}
}

// Remove drops e (its client left).
func (s *Server) Remove(e *Entry) {
	s.mu.Lock()
	_, was := s.entries[e]
	delete(s.entries, e)
	e.gone = true
	s.changed = s.changed || was
	s.mu.Unlock()
	if was {
		logx.Event("queue_leave", logx.F{"job": e.Job.ID, "label": e.Job.Label, "pos": e.Pos})
		s.Kick()
	}
}

func send(e *Entry, m Msg) {
	select {
	case e.out <- m:
	default: // a client that does not read; it gets the next update
	}
}

// Evaluate runs one decision round over the whole queue, in order. Admitted
// jobs leave the queue and are told "go"; the rest are told their new
// position or reason when either changed.
func (s *Server) Evaluate() {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ahead []int
	var head *state.Job
	var rows []TableRow
	haveRows := false
	for _, e := range s.sortedLocked() {
		pos := len(ahead) + 1
		if e.Job.QueuedAt == 0 {
			e.Job.QueuedAt = e.QueuedAt
		}
		h := head
		if h == nil {
			h = e.Job
		}
		reason := s.D.Decide(e.Job, EffPrio(e), pos, ahead, h)
		if reason == "" {
			if err := s.D.Admitted(e.Job); err != nil {
				reason = "cannot record the running job: " + err.Error()
				logx.Event("error", logx.F{"where": "queue_admitted", "job": e.Job.ID, "error": err.Error()})
			} else {
				delete(s.entries, e)
				s.changed = true
				jc := *e.Job
				goMsg := Msg{Op: "go", Job: &jc, Prio: e.Prio, QueuedAt: e.QueuedAt}
				select { // "go" is never dropped: make room by dropping a stale "wait"
				case e.out <- goMsg:
				default:
					select {
					case <-e.out:
					default:
					}
					e.out <- goMsg
				}
				continue
			}
		}
		// §16.3 item 5: a job that cannot start even with every ramroom job gone is
		// held back by other programs, not by anyone in the queue: it neither blocks
		// (as head or by its priority) nor counts as ahead; the next job that can
		// fit becomes the protected head.
		if inf, ok := s.D.(interface{ HeadInfeasible(*state.Job) bool }); ok && inf.HeadInfeasible(e.Job) {
			logx.Event("infeasible_skipped", logx.F{"job": e.Job.ID, "label": e.Job.Label, "need_mb": e.Job.NeedMB})
		} else {
			ahead = append(ahead, EffPrio(e))
			if head == nil {
				head = e.Job
			}
		}
		var table *Table
		now := s.Now()
		if s.Rows != nil && (e.tableAt.IsZero() || now.Sub(e.tableAt) >= TableEvery) {
			if !haveRows {
				rows, haveRows = s.Rows(), true
			}
			first := e.tableAt.IsZero()
			if len(rows) > 0 && (first || tableChanged(e.tableRows, rows)) {
				table = &Table{Rows: rows}
				if s.ETA != nil {
					table.ETA = s.ETA(e.Job, pos)
				}
				ids := make([]string, len(rows))
				for i, r := range rows {
					ids[i] = r.ID
				}
				logx.Event("wait_table", logx.F{"job": e.Job.ID, "pos": pos, "first": first, "rows": len(rows), "ids": ids,
					"top_over_mb": rows[0].OverMB, "eta": table.ETA})
				e.tableRows, e.tableAt = rows, now
			}
		}
		if e.Pos != pos || e.Reason != reason || table != nil {
			e.Pos, e.Reason = pos, reason
			send(e, Msg{Op: "wait", Pos: pos, Reason: reason, Prio: e.Prio, QueuedAt: e.QueuedAt, Table: table})
		}
	}
}

// Loop decides every interval and whenever kicked, until stop closes.
func (s *Server) Loop(interval time.Duration, stop <-chan struct{}) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		s.Evaluate()
		select {
		case <-stop:
			return
		case <-t.C:
		case <-s.kick:
		}
	}
}

// Listen opens the socket at path. The daemon lock guarantees only one daemon,
// so a socket file still there is a leftover of one that died.
func Listen(path string) (net.Listener, error) {
	os.Remove(path)
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	os.Chmod(path, 0o600)
	return l, nil
}

// Serve accepts clients until l is closed.
func (s *Server) Serve(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go s.handle(c)
	}
}

// Close drops every client connection (the daemon is stopping); clients join
// the next daemon with their original place.
func (s *Server) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.conns {
		c.Close()
	}
}

func (s *Server) handle(c net.Conn) {
	s.mu.Lock()
	s.conns[c] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.conns, c)
		s.mu.Unlock()
		c.Close()
	}()
	dec := json.NewDecoder(c)
	var m Msg
	if err := dec.Decode(&m); err != nil {
		return
	}
	if m.Op != "join" {
		json.NewEncoder(c).Encode(s.op(m))
		return
	}
	if m.Job == nil || m.Job.ID == "" {
		return
	}
	if m.QueuedAt == 0 {
		m.QueuedAt = float64(s.Now().UnixNano()) / 1e9
	}
	m.Job.Prio, m.Job.QueuedAt = m.Prio, m.QueuedAt
	e := &Entry{Job: m.Job, Prio: m.Prio, QueuedAt: m.QueuedAt, out: make(chan Msg, 16)}
	if m.Urgent != "" {
		if why := s.allowUrgent(e); why != "" {
			e.out <- Msg{Op: "note", Text: why}
		} else {
			e.Urgent = m.Urgent
		}
	}
	closed := make(chan struct{})
	go func() { // the client never sends more; a read returning means it went away
		var x Msg
		for dec.Decode(&x) == nil {
		}
		close(closed)
	}()
	s.Add(e)
	enc := json.NewEncoder(c)
	for {
		select {
		case out := <-e.out:
			if out.Op == "wait" || out.Op == "go" || out.Op == "note" {
				out.Urgent = e.Urgent
			}
			if err := enc.Encode(out); err != nil {
				s.Remove(e)
				return
			}
			if out.Op == "go" {
				return
			}
		case <-closed:
			s.Remove(e)
			return
		}
	}
}
