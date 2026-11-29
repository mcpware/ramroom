// Package progress reads how far a job is from what it prints (spec-ramd-go
// §12.5): only what the job itself says, nothing guessed from history. The
// supervisor passes the job's output through unchanged and keeps just the
// last line in memory (at most MaxLine bytes); no file is written.
package progress

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MaxLine caps the remembered line.
const MaxLine = 4096

// Reading is one progress figure seen in the output.
type Reading struct {
	Fraction float64 // 0..1
	ETA      float64 // seconds left as the job itself printed it (tqdm), 0 = not given
	Source   string  // "tqdm", "percent", "count"
}

var (
	// tqdm: " 37%|███▋      | 37/100 [00:12<00:20,  3.08it/s]"
	tqdmRE = regexp.MustCompile(`(\d{1,3})%\|.*?\|\s*(\d+(?:\.\d+)?[kMG]?)/(\d+(?:\.\d+)?[kMG]?)\s*\[([\d:]+)<([\d:?]+)`)
	pctRE  = regexp.MustCompile(`(?:^|[^\d.])(\d{1,3}(?:\.\d+)?)\s?%`)
	// "Epoch 3/10", "step 120/500", "[12/50]", "12/50": n ≤ total
	countRE = regexp.MustCompile(`(?i)(?:^|[\s\[(:#])(?:epoch|step|batch|iter(?:ation)?|chunk|shard|file|item|task|round|trial|fold)?\s*(\d+)\s*/\s*(\d+)(?:$|[\s\])|,:])`)
)

func clock(s string) (float64, bool) { // "00:20", "1:02:03"
	parts := strings.Split(s, ":")
	t := 0.0
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return 0, false
		}
		t = t*60 + float64(n)
	}
	return t, true
}

// Parse finds a progress figure in one line; ok=false if there is none.
func Parse(line string) (Reading, bool) {
	if m := tqdmRE.FindStringSubmatch(line); m != nil {
		pct, _ := strconv.ParseFloat(m[1], 64)
		r := Reading{Fraction: pct / 100, Source: "tqdm"}
		if eta, ok := clock(m[5]); ok {
			r.ETA = eta
		}
		return r, pct <= 100
	}
	if ms := pctRE.FindAllStringSubmatch(line, -1); ms != nil {
		pct, _ := strconv.ParseFloat(ms[len(ms)-1][1], 64)
		if pct <= 100 {
			return Reading{Fraction: pct / 100, Source: "percent"}, true
		}
	}
	if ms := countRE.FindAllStringSubmatch(line, -1); ms != nil {
		m := ms[len(ms)-1]
		n, _ := strconv.Atoi(m[1])
		total, _ := strconv.Atoi(m[2])
		if total > 1 && n <= total {
			return Reading{Fraction: float64(n) / float64(total), Source: "count"}, true
		}
	}
	return Reading{}, false
}

// Tracker is fed the job's output and remembers only the latest reading.
type Tracker struct {
	mu   sync.Mutex
	line []byte
	last Reading
	seen bool
	at   time.Time
	Now  func() time.Time
}

// Write implements io.Writer: split on \n and \r (progress bars redraw with \r).
func (t *Tracker) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, b := range p {
		if b == '\n' || b == '\r' {
			t.endLine()
			continue
		}
		if len(t.line) < MaxLine {
			t.line = append(t.line, b)
		}
	}
	if len(t.line) > 0 { // a bar still being drawn counts too
		if r, ok := Parse(string(t.line)); ok {
			t.set(r)
		}
	}
	return len(p), nil
}

func (t *Tracker) endLine() {
	if len(t.line) > 0 {
		if r, ok := Parse(string(t.line)); ok {
			t.set(r)
		}
	}
	t.line = t.line[:0]
}

func (t *Tracker) set(r Reading) {
	now := time.Now
	if t.Now != nil {
		now = t.Now
	}
	t.last, t.seen, t.at = r, true, now()
}

// Last returns the latest reading and when it was seen.
func (t *Tracker) Last() (Reading, time.Time, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.last, t.at, t.seen
}

// Remaining: the job's own ETA if it printed one (less the time since), else
// elapsed ÷ fraction − elapsed. ok=false when nothing can be said yet.
func Remaining(r Reading, seenAt time.Time, started time.Time, now time.Time) (float64, bool) {
	if r.ETA > 0 {
		left := r.ETA - now.Sub(seenAt).Seconds()
		if left < 0 {
			left = 0
		}
		return left, true
	}
	if r.Fraction <= 0 || r.Fraction > 1 {
		return 0, false
	}
	elapsed := seenAt.Sub(started).Seconds()
	left := elapsed/r.Fraction - elapsed - now.Sub(seenAt).Seconds()
	if left < 0 {
		left = 0
	}
	return left, true
}
