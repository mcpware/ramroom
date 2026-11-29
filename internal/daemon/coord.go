package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/mcpware/ramroom/internal/events"
	"github.com/mcpware/ramroom/internal/logx"
	"github.com/mcpware/ramroom/internal/msg"
	"github.com/mcpware/ramroom/internal/queue"
)

// Experimental conversation coordination (spec-ramd-go §12.2-12.3), off by
// default (config coord = "on"). Kept narrow on purpose: one line per
// conversation saying what it is doing, and short messages about memory and
// the queue. Everything is "now" and expires: notes are replaced, messages go
// after a day, and what expires is moved to coord-archive.jsonl (capped).
// All of it lives in the daemon's memory; a daemon restart clears it.

// Limits (judgment, to be tuned during the trial; spec §12.2-12.3).
const (
	coordMaxChars   = 200
	coordPerHour    = 10
	coordMsgTTL     = 24 * time.Hour
	coordNoteStale  = 2 * time.Hour
	coordArchiveMax = 5 << 20
)

// CoordWho identifies the conversation sending an op.
type CoordWho struct {
	Owner   string `json:"owner"`
	Session string `json:"session"`
	Text    string `json:"text,omitempty"`
	To      string `json:"to,omitempty"`
}

// Note is one conversation's line.
type Note struct {
	Owner   string  `json:"owner"`
	Session string  `json:"session"`
	Text    string  `json:"text"`
	T       float64 `json:"t"`
	Stale   bool    `json:"stale,omitempty"` // no update for 2 h and no job running
}

// CoordMsg is one message.
type CoordMsg struct {
	From        string  `json:"from"`
	FromSession string  `json:"from_session"`
	To          string  `json:"to,omitempty"` // "" = everyone
	ToSession   string  `json:"to_session,omitempty"`
	Text        string  `json:"text"`
	T           float64 `json:"t"`
}

type coordState struct {
	mu    sync.Mutex
	notes map[string]*Note // by session key
	msgs  []CoordMsg
	sent  map[string][]float64
}

func newCoord() *coordState {
	return &coordState{notes: map[string]*Note{}, sent: map[string][]float64{}}
}

func whoKey(w CoordWho) string {
	if w.Session != "" {
		return w.Session
	}
	return w.Owner
}

func (d *Daemon) coordOp(m queue.Msg) queue.Msg {
	if !d.C.Coord {
		return queue.Msg{Op: "reply", Text: msg.T("協調功能未開（測試版，設定 coord = \"on\" 先用得）", "coordination is off (experimental; set coord = \"on\" to use it)")}
	}
	b, _ := json.Marshal(m.Data)
	var w CoordWho
	json.Unmarshal(b, &w)
	now := d.nowF()
	c := d.coord
	c.mu.Lock()
	defer c.mu.Unlock()
	switch m.Op {
	case "note":
		w.Text = strings.TrimSpace(w.Text)
		if w.Text == "" || len([]rune(w.Text)) > coordMaxChars {
			return queue.Msg{Op: "reply", Text: fmt.Sprintf(msg.T("要寫一句，最多 %d 個字", "write one line, at most %d characters"), coordMaxChars)}
		}
		k := whoKey(w)
		c.notes[k] = &Note{Owner: w.Owner, Session: w.Session, Text: w.Text, T: now}
		logx.Event("coord_note", logx.F{"owner": w.Owner, "session": w.Session})
		return queue.Msg{Op: "reply", OK: true, Text: msg.T("記低咗（蓋過之前嗰句）", "noted (replaces your previous line)")}
	case "say":
		w.Text = strings.TrimSpace(w.Text)
		if w.Text == "" || len([]rune(w.Text)) > coordMaxChars {
			return queue.Msg{Op: "reply", Text: fmt.Sprintf(msg.T("訊息最多 %d 個字", "a message is at most %d characters"), coordMaxChars)}
		}
		k := whoKey(w)
		var recent []float64
		for _, t := range c.sent[k] {
			if now-t < 3600 {
				recent = append(recent, t)
			}
		}
		if len(recent) >= coordPerHour {
			c.sent[k] = recent
			return queue.Msg{Op: "reply", Text: fmt.Sprintf(msg.T("呢個對話一個鐘最多發 %d 條", "a conversation may send at most %d messages an hour"), coordPerHour)}
		}
		c.sent[k] = append(recent, now)
		cm := CoordMsg{From: w.Owner, FromSession: w.Session, Text: w.Text, T: now}
		if w.To != "" {
			to := d.findConversation(w.To)
			if to == nil {
				return queue.Msg{Op: "reply", Text: fmt.Sprintf(msg.T("搵唔到對話 %q（`ramroom status` 睇有邊啲）", "no conversation %q (see `ramroom status`)"), w.To)}
			}
			cm.To, cm.ToSession = to.Owner, to.Session
		}
		c.msgs = append(c.msgs, cm)
		logx.Event("coord_say", logx.F{"from": w.Owner, "to": cm.To})
		if cm.ToSession != "" { // straight into the other session (Claude's monitor; Codex sees it in status)
			events.Append(d.C.EventsFile(), events.Event{Session: cm.ToSession, Kind: "message",
				Text: fmt.Sprintf("%s: %s", w.Owner, w.Text)})
		}
		return queue.Msg{Op: "reply", OK: true, Text: msg.T("發咗", "sent")}
	case "inbox":
		k := whoKey(w)
		var out []CoordMsg
		for _, x := range c.msgs {
			from := x.FromSession
			if from == "" {
				from = x.From
			}
			if from == k {
				continue
			}
			if x.To == "" || x.ToSession == w.Session || (x.ToSession == "" && x.To == w.Owner) {
				out = append(out, x)
			}
		}
		return queue.Msg{Op: "reply", OK: true, Data: out}
	case "notes":
		var out []Note
		for _, n := range c.notes {
			out = append(out, *n)
		}
		return queue.Msg{Op: "reply", OK: true, Data: out}
	}
	return queue.Msg{Op: "reply", Text: "unknown op " + m.Op}
}

// findConversation matches a note's owner or session id (prefix of 4+).
func (d *Daemon) findConversation(name string) *Note {
	for _, n := range d.coord.notes {
		if n.Owner == name || n.Session == name || len(name) >= 4 && strings.HasPrefix(n.Session, name) {
			return n
		}
	}
	return nil
}

// coordHousekeep: expire messages, drop notes of sessions that are gone,
// mark idle ones stale; what expires goes to the capped archive.
func (d *Daemon) coordHousekeep(liveSessions map[string]bool, jobOwners map[string]bool) {
	if !d.C.Coord {
		return
	}
	now := d.nowF()
	c := d.coord
	c.mu.Lock()
	defer c.mu.Unlock()
	var keep []CoordMsg
	var gone []any
	for _, x := range c.msgs {
		if now-x.T > coordMsgTTL.Seconds() {
			gone = append(gone, map[string]any{"kind": "message", "msg": x})
		} else {
			keep = append(keep, x)
		}
	}
	c.msgs = keep
	for k, n := range c.notes {
		busy := jobOwners[n.Session] || jobOwners[n.Owner]
		if n.Session != "" && !liveSessions[n.Session] && !busy {
			gone = append(gone, map[string]any{"kind": "note", "note": *n})
			delete(c.notes, k)
			continue
		}
		n.Stale = now-n.T > coordNoteStale.Seconds() && !busy
	}
	if len(gone) > 0 {
		d.archiveCoord(gone)
	}
}

func (d *Daemon) archiveCoord(items []any) {
	p := d.C.CoordArchive()
	if fi, err := os.Stat(p); err == nil && fi.Size() > coordArchiveMax {
		os.Rename(p, p+".1") // at most two files
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		logx.Event("error", logx.F{"where": "coord_archive", "error": err.Error()})
		return
	}
	defer f.Close()
	for _, it := range items {
		b, _ := json.Marshal(it)
		f.Write(append(b, '\n'))
	}
}
