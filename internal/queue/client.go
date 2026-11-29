package queue

import (
	"encoding/json"
	"errors"
	"net"
	"time"

	"github.com/mcpware/ramroom/internal/state"
)

// ErrLost: the connection to the daemon broke before "go" (the daemon
// stopped or restarted). The caller joins again with the same queued_at.
var ErrLost = errors.New("lost the connection to the ramroom daemon")

// ErrTimeout: the caller's deadline passed while waiting.
var ErrTimeout = errors.New("gave up waiting")

// Dial connects to the daemon's socket.
func Dial(path string, timeout time.Duration) (net.Conn, error) {
	return net.DialTimeout("unix", path, timeout)
}

// Join waits in the queue on c until "go" (returns the job as admitted by
// the daemon), the deadline (zero = none), or a broken connection.
// onWait is called for every position/reason update; table is the running
// jobs when the daemon shows them (spec-ramd-go §16.13 item 3), else nil.
// urgent (may be "") asks to be marked urgent; a refusal arrives as onWait(0, why).
func Join(c net.Conn, j *state.Job, prio int, queuedAt float64, urgent string, deadline time.Time, onWait func(pos int, reason string, table *Table)) (*state.Job, error) {
	defer c.Close()
	if err := json.NewEncoder(c).Encode(Msg{Op: "join", Job: j, Prio: prio, QueuedAt: queuedAt, Urgent: urgent}); err != nil {
		return nil, ErrLost
	}
	dec := json.NewDecoder(c)
	for {
		if !deadline.IsZero() {
			c.SetReadDeadline(deadline)
		}
		var m Msg
		if err := dec.Decode(&m); err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				return nil, ErrTimeout
			}
			return nil, ErrLost
		}
		switch m.Op {
		case "wait":
			if onWait != nil {
				onWait(m.Pos, m.Reason, m.Table)
			}
		case "note":
			if onWait != nil {
				onWait(0, m.Text, nil)
			}
		case "go":
			if m.Job == nil {
				return nil, ErrLost
			}
			return m.Job, nil
		}
	}
}

// Ask sends one control message (bump, reserve, ...) and returns the reply.
func Ask(path string, m Msg) (Msg, error) {
	c, err := Dial(path, 2*time.Second)
	if err != nil {
		return Msg{}, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	if err := json.NewEncoder(c).Encode(m); err != nil {
		return Msg{}, err
	}
	var r Msg
	if err := json.NewDecoder(c).Decode(&r); err != nil {
		return Msg{}, err
	}
	return r, nil
}

// Progress is what a supervisor reports (spec-ramd-go §12.5).
type Progress struct {
	Fraction float64 `json:"fraction"`
	ETA      float64 `json:"eta,omitempty"`
	Source   string  `json:"source"`
	SeenAt   float64 `json:"seen_at"`
}
