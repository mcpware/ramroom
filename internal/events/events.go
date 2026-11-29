// Package events carries job notices to the session that owns the job
// (spec-ramd-go §5, replacing the Python ramd's undocumented Claude socket).
// Writers append to events.jsonl; `ramroom watch` (a Claude Code plugin monitor)
// prints the lines that belong to its session. Each session keeps a byte
// offset, so a notice written while the session was closed is printed when it
// comes back (the old pending_notices.jsonl retry).
package events

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Event is one line of events.jsonl.
type Event struct {
	T       float64 `json:"t"`
	ID      string  `json:"id"`
	Session string  `json:"session"`
	Job     string  `json:"job"`
	Label   string  `json:"label"`
	Kind    string  `json:"kind"` // queued started finished stopped oom_killed runaway frozen
	Text    string  `json:"text"`
}

func newID() string {
	b := make([]byte, 5)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Append writes one event. A job without an owning session has nobody to
// tell; the event is still written so `ramroom status` can show it.
func Append(file string, e Event) error {
	if e.T == 0 {
		e.T = float64(time.Now().UnixNano()) / 1e9
	}
	if e.ID == "" {
		e.ID = newID()
	}
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(b, '\n'))
	return err
}

var safeSession = regexp.MustCompile(`[^A-Za-z0-9_-]`)

func offsetPath(dir, session string) string {
	return filepath.Join(dir, "watch", safeSession.ReplaceAllString(session, "_")+".offset")
}

func readOffset(p string) int64 {
	b, err := os.ReadFile(p)
	if err != nil {
		return -1
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return -1
	}
	return n
}

func writeOffset(p string, n int64) {
	os.MkdirAll(filepath.Dir(p), 0o700)
	tmp := p + ".tmp"
	if os.WriteFile(tmp, []byte(strconv.FormatInt(n, 10)), 0o600) != nil || os.Rename(tmp, p) != nil {
		os.Remove(tmp) // never leave it (spec-ramd-go §13.5); the next write tries again
	}
}

// Format is the one line a session sees.
func Format(e Event) string {
	when := time.Unix(int64(e.T), 0).Format("15:04:05")
	text := strings.ReplaceAll(e.Text, "\n", " ")
	return fmt.Sprintf("ramroom %s [%s] %s (job %s): %s", when, e.Kind, e.Label, e.Job, text)
}

// Pending returns the events for session that its watcher has not printed yet.
func Pending(stateDir, file, session string) []Event {
	off := readOffset(offsetPath(stateDir, session))
	var out []Event
	scan(file, off, func(e Event, _ int64) {
		if e.Session == session {
			out = append(out, e)
		}
	})
	return out
}

// scan reads complete lines from offset (−1 = beginning).
func scan(file string, off int64, fn func(Event, int64)) int64 {
	f, err := os.Open(file)
	if err != nil {
		if off < 0 {
			return 0
		}
		return off
	}
	defer f.Close()
	if off < 0 {
		off = 0
	}
	if fi, err := f.Stat(); err == nil && fi.Size() < off { // file was rotated
		off = 0
	}
	f.Seek(off, io.SeekStart)
	r := bufio.NewReader(f)
	pos := off
	for {
		line, err := r.ReadBytes('\n')
		if err != nil { // incomplete last line: re-read next time
			return pos
		}
		pos += int64(len(line))
		var e Event
		if json.Unmarshal(line, &e) == nil {
			fn(e, pos)
		}
	}
}

// Watch prints this session's events forever (or until stop is closed).
// On a session's first watch it starts at the end of the file, so an
// install does not replay old history; afterwards it resumes where it was.
func Watch(stateDir, file, session string, w io.Writer, poll time.Duration, stop <-chan struct{}) {
	op := offsetPath(stateDir, session)
	off := readOffset(op)
	if off < 0 {
		if fi, err := os.Stat(file); err == nil {
			off = fi.Size()
		} else {
			off = 0
		}
		writeOffset(op, off)
	}
	for {
		newOff := scan(file, off, func(e Event, _ int64) {
			if e.Session == session {
				fmt.Fprintln(w, Format(e))
			}
		})
		if newOff != off {
			off = newOff
			writeOffset(op, off)
		}
		select {
		case <-stop:
			return
		case <-time.After(poll):
		}
	}
}

// Since returns every event newer than t (for `ramroom status`).
func Since(file string, t float64) []Event {
	var out []Event
	scan(file, 0, func(e Event, _ int64) {
		if e.T >= t {
			out = append(out, e)
		}
	})
	return out
}

// Trim starts events.jsonl afresh once every session that watches it has read
// all of it and it is over minBytes (spec-ramd-go §13.4). Offsets of sessions
// whose watcher has not moved for staleAfter are deleted first, so a session
// that is gone does not keep the file forever. After the rename the watchers'
// offsets are set to 0: a watcher whose offset is past the end of the new file
// also starts at 0 (scan), so no new event is skipped. An event appended in
// the instant between the check and the rename can be lost; that window is
// the price of not making every writer take a lock.
func Trim(stateDir, file string, minBytes int64, staleAfter time.Duration, now time.Time) bool {
	fi, err := os.Stat(file)
	if err != nil || fi.Size() < minBytes {
		return false
	}
	offs, _ := filepath.Glob(filepath.Join(stateDir, "watch", "*.offset"))
	var live []string
	for _, p := range offs {
		ofi, err := os.Stat(p)
		if err != nil {
			continue
		}
		if now.Sub(ofi.ModTime()) > staleAfter {
			// A live watcher rewrites its offset whenever the file grows, so an
			// offset untouched this long belongs to a session that is gone. (A
			// live one keeps its position in memory and starts over at 0 below.)
			os.Remove(p)
			continue
		}
		if readOffset(p) < fi.Size() {
			return false // someone still has unread events
		}
		live = append(live, p)
	}
	if err := os.Rename(file, file+".old"); err != nil {
		return false
	}
	for _, p := range live {
		writeOffset(p, 0)
	}
	os.Remove(file + ".old")
	return true
}
