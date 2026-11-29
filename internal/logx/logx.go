// Package logx writes the JSON-lines event log (spec-ramd §7): one line per
// decision, readable without the source. Logging never takes the tool down.
//
// spec-ramd-go §13.4: by default only events where something changed or went
// wrong are written; routine steps (a job asked, queued, admitted, started,
// ended) only with log_detail = "full". The file is capped: once it passes
// the size limit it becomes <log>.1 (replacing the old one) and a new file
// starts, so at most two files exist.
package logx

import (
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"
)

var (
	mu       sync.Mutex
	path     string
	maxBytes int64 = 5 << 20
	full     bool
)

// Routine are the per-job steps that happen tens of thousands of times
// (11-28 laptop log: queue_wait 40,604, queue_enter 29,064, run_request
// 29,036, admit 28,649, launch 28,647 lines in 12 days). "backfill" is not
// routine: spec-ramd-go §16.3 item 4 logs every skip-ahead with its reasons.
var Routine = map[string]bool{
	"run_request": true, "queue_enter": true, "queue_wait": true, "admit": true, "launch": true,
	"job_end": true, "notice": true, "fast_lane": true, "daily_lane": true,
	"estimate_similar": true, "estimate_unknown": true, "infeasible_skipped": true, "estimate_variant": true,
	"status_stop_order": true, "detach": true, "checkpoint_note": true, "watch_start": true, "watch_no_session": true,
	// spec-ramd-go §16.5-16.7: the hook runs before every shell command
	"hint_quiet": true, "hint": true, "auto_queue_skip": true,
}

// SetFile points the log at path (the state dir's ramroom.log).
func SetFile(p string) {
	mu.Lock()
	path = p
	mu.Unlock()
}

// Ready reports whether a log file is set (events before that are dropped).
func Ready() bool {
	mu.Lock()
	defer mu.Unlock()
	return path != ""
}

// Configure sets the size cap (MB) and whether routine events are written.
func Configure(maxMB float64, fullDetail bool) {
	mu.Lock()
	if maxMB > 0 {
		maxBytes = int64(maxMB * (1 << 20))
	}
	full = fullDetail
	mu.Unlock()
}

// F is a field set for one event.
type F map[string]any

// Event appends {"t","proc","event",...fields} to the log.
func Event(kind string, fields F) {
	rec := make(map[string]any, len(fields)+3)
	for k, v := range fields {
		rec[k] = v
	}
	rec["t"] = time.Now().UTC().Format("2006-01-02T15:04:05Z")
	rec["proc"] = os.Getpid()
	rec["event"] = kind
	b, err := json.Marshal(rec)
	if err != nil {
		b = []byte(fmt.Sprintf(`{"event":%q,"marshal_error":%q}`, kind, err.Error()))
	}
	if os.Getenv("RAMROOM_LOG_STDERR") == "1" {
		fmt.Fprintln(os.Stderr, string(b))
	}
	mu.Lock()
	p, limit, keepRoutine := path, maxBytes, full
	mu.Unlock()
	if p == "" || (Routine[kind] && !keepRoutine) {
		return
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ramroom: cannot write log %s: %v\n", p, err)
		return
	}
	f.Write(append(b, '\n'))
	fi, err := f.Stat()
	f.Close()
	if err == nil && fi.Size() > limit {
		// Several processes write this file. If two rotate at once, one rename
		// moves a nearly empty file over <log>.1: at worst one chunk of old
		// lines is lost, never the current one.
		os.Rename(p, p+".1")
	}
}
