// Package survey reads the user's own recent Claude Code and Codex sessions
// and the system's out-of-memory log, so setup can suggest settings that fit
// how this person works (spec-ramd-go §6.5). It only reads.
package survey

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/mcpware/ramroom/internal/config"
	"github.com/mcpware/ramroom/internal/logx"
	"github.com/mcpware/ramroom/internal/plat"
	"github.com/mcpware/ramroom/internal/runner"
)

// Options says where to look and over how long.
type Options struct {
	Days      int
	ClaudeDir string // ~/.claude/projects
	CodexDir  string // ~/.codex/sessions
	Now       time.Time
	P         plat.Platform
}

// Source is one place survey read, with what happened (spec-ramd-go §6.5:
// a source that could not be read is never reported as empty).
type Source struct {
	Name   string `json:"name"`
	Status string `json:"status"` // "ok", "empty", "failed", "skipped"
	Files  int    `json:"files,omitempty"`
	Lines  int    `json:"lines,omitempty"`
	Bad    int    `json:"bad_lines,omitempty"`
	Error  string `json:"error,omitempty"`
}

// Dist is a distribution summary.
type Dist struct {
	N   int     `json:"n"`
	P50 float64 `json:"p50"`
	P75 float64 `json:"p75"`
	P90 float64 `json:"p90"`
	Max float64 `json:"max"`
}

// Folder is one working folder.
type Folder struct {
	Path          string  `json:"path"`
	Sessions      int     `json:"sessions"`
	UserMessages  int     `json:"user_messages"`
	MedianSpanMin float64 `json:"median_session_min"`
}

// Command is one kind of Bash command (by ramroom label).
type Command struct {
	Label     string  `json:"label"`
	Runs      int     `json:"runs"`
	Long      int     `json:"runs_2min_plus"`
	LongestS  float64 `json:"longest_s"`
	KillSigns int     `json:"kill_signs"`
}

// Example points at one place in a transcript worth reading.
type Example struct {
	File string    `json:"file"`
	T    time.Time `json:"t"`
	What string    `json:"what"`
}

// AgentBrowser is a browser an AI is driving right now (spec-ramd-go §6.6).
type AgentBrowser struct {
	PID     int     `json:"pid"`
	Name    string  `json:"name"`
	Marker  string  `json:"marker"`
	TreeMB  float64 `json:"tree_mb"`
	AgeMin  float64 `json:"age_min"`
	Suggest string  `json:"suggest"`
}

var (
	automationMarkers = []string{"--remote-debugging-port", "--remote-debugging-pipe", "--enable-automation", "--headless", "ms-playwright", "puppeteer", "webdriver"}
)

// agentBrowsers: main browser processes carrying an automation flag, with
// the memory of their whole process tree.
func agentBrowsers(p plat.Platform, procs []plat.Proc) []AgentBrowser {
	kids := map[int][]plat.Proc{}
	for _, q := range procs {
		kids[q.PPID] = append(kids[q.PPID], q)
	}
	var tree func(pid int, depth int) float64
	tree = func(pid int, depth int) float64 {
		if depth > 50 {
			return 0
		}
		mb := 0.0
		for _, k := range kids[pid] {
			mb += k.RSSMB + tree(k.PID, depth+1)
		}
		return mb
	}
	var out []AgentBrowser
	for _, q := range procs {
		cmd := strings.Join(q.Args, " ")
		if !config.IsBrowserName(q.Name) || strings.Contains(cmd, "--type=") {
			continue
		}
		for _, m := range automationMarkers {
			if strings.Contains(cmd, m) {
				out = append(out, AgentBrowser{PID: q.PID, Name: q.Name, Marker: m, TreeMB: math.Round(q.RSSMB + tree(q.PID, 0)),
					AgeMin:  math.Round(p.StartedMinAgo(q)),
					Suggest: fmt.Sprintf(`--stop-first "name=AI browser (%s),args=%s,when=queue"`, m, m)})
				break
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TreeMB > out[j].TreeMB })
	return out
}

// Report is everything survey found.
type Report struct {
	Days             int             `json:"days"`
	Since            time.Time       `json:"since"`
	Sources          []Source        `json:"sources"`
	Sessions         int             `json:"sessions"`
	Concurrent       Dist            `json:"concurrent_sessions_per_10min"`
	BusiestDay       string          `json:"busiest_day"`
	BusiestDayMax    int             `json:"busiest_day_max_concurrent"`
	ReturnGapsMin    Dist            `json:"return_gaps_min"`
	SuggestedIdleMin float64         `json:"suggested_session_idle_min"` // 0 = too few gaps, keep the default
	Folders          []Folder        `json:"folders"`
	Commands         []Command       `json:"commands"`
	BackgroundRuns   int             `json:"background_runs"`
	KillSigns        int             `json:"kill_signs"`
	KillExamples     []Example       `json:"kill_examples"`
	OOM              []plat.OOMEvent `json:"oom_events"`
	OOMByProc        map[string]int  `json:"oom_by_process"`
	MachineOOM       int             `json:"machine_oom_kills"`
	TotalMB          float64         `json:"total_mb"`
	Top              []plat.Proc     `json:"top_programs"`
	AgentBrowsers    []AgentBrowser  `json:"agent_browsers"`
	Took             float64         `json:"took_s"`
}

// Signs that a failed command was killed for lack of memory (§6.5 point 5).
// Only failed results count: a successful grep that prints "Killed" is not one.
var (
	memErrRE     = regexp.MustCompile(`(?i)(out of memory|memoryerror|cannot allocate memory|javascript heap out of memory|std::bad_alloc)`)
	claudeExitRE = regexp.MustCompile(`^(?:"|\[\{"type":"text","text":")?Exit code (\d+)`)
	codexExitRE  = regexp.MustCompile(`exit_code\W{1,4}(\d+)`)
)

// killedForMemory: exit 137 (SIGKILL, what the kernel's OOM killer sends) or a
// memory error message in a failed command's output.
func killedForMemory(exit string, failed bool, out []byte) bool {
	return exit == "137" || (failed && memErrRE.Match(out))
}

// lightTools never need much RAM, so they are left out of the commands table
// (shell keywords too: the label of a loop says nothing about what it runs).
var lightTools = map[string]bool{}

// light: a label that says nothing about memory: a light tool, a shell
// keyword, a variable ($D) or a function definition (f(){).
func light(label string) bool {
	first := strings.Fields(label + " x")[0]
	return lightTools[first] || strings.HasPrefix(first, "$") || strings.HasPrefix(first, "%") || strings.ContainsAny(first, "(){}")
}

func init() {
	for _, t := range strings.Fields(`cd ls cat head tail sed awk grep rg find wc echo printf jq git gh ssh scp rsync tmux sleep
		curl wget tee sort uniq cut tr xargs diff stat du df date pgrep pkill kill ps mkdir rm cp mv touch chmod ln which
		test true false realpath basename dirname readlink file less column env export source journalctl systemctl
		for while if until case set unknown`) {
		lightTools[t] = true
	}
}

const (
	bucket     = 10 * time.Minute
	gapMin     = 10.0      // minutes: shorter gaps are one sitting
	gapMax     = 24 * 60.0 // minutes: longer gaps are another day, not a return
	longRunS   = 120.0
	minGaps    = 20
	idleLo     = 30.0
	idleHi     = 240.0
	maxScanLen = 64 << 20 // one transcript line can carry a large tool output
)

type session struct {
	cwd   string
	first time.Time
	last  time.Time
	human []time.Time
}

type collector struct {
	since    time.Time
	sessions map[string]*session
	buckets  map[int64]map[string]bool
	cmds     map[string]*Command
	bg       int
	kills    int
	examples []Example
}

func (c *collector) touch(id, cwd string, t time.Time) *session {
	s := c.sessions[id]
	if s == nil {
		s = &session{cwd: cwd, first: t, last: t}
		c.sessions[id] = s
	}
	if s.cwd == "" {
		s.cwd = cwd
	}
	if t.Before(s.first) {
		s.first = t
	}
	if t.After(s.last) {
		s.last = t
	}
	b := t.Truncate(bucket).Unix()
	if c.buckets[b] == nil {
		c.buckets[b] = map[string]bool{}
	}
	c.buckets[b][id] = true
	return s
}

func (c *collector) kill(file string, t time.Time, what string) {
	c.kills++
	if len(c.examples) < 5 {
		c.examples = append(c.examples, Example{File: file, T: t, What: what})
	}
}

// Run reads every source and returns the report.
func Run(o Options) *Report {
	start := time.Now()
	since := o.Now.AddDate(0, 0, -o.Days)
	r := &Report{Days: o.Days, Since: since, OOMByProc: map[string]int{}}
	c := &collector{since: since, sessions: map[string]*session{}, buckets: map[int64]map[string]bool{}, cmds: map[string]*Command{}}
	logx.Event("survey_start", logx.F{"days": o.Days, "claude_dir": o.ClaudeDir, "codex_dir": o.CodexDir})

	r.Sources = append(r.Sources, scanDir("claude", o.ClaudeDir, since, func(path string) (int, int, error) {
		return c.claudeFile(path)
	}, func(path string, d fs.DirEntry) bool { // ~/.claude/projects/<project>/<session>.jsonl only (not subagents)
		rel, _ := filepath.Rel(o.ClaudeDir, path)
		return strings.Count(rel, string(filepath.Separator)) == 1
	}))
	r.Sources = append(r.Sources, scanDir("codex", o.CodexDir, since, func(path string) (int, int, error) {
		return c.codexFile(path)
	}, nil))

	if o.P != nil {
		ev, err := o.P.OOMEvents(since)
		src := Source{Name: "system-oom-log", Status: "ok", Lines: len(ev)}
		switch {
		case errors.Is(err, plat.ErrUnsupported):
			src.Status, src.Error = "skipped", "this platform's out-of-memory log is not read yet"
		case err != nil:
			src.Status, src.Error = "failed", err.Error()
		case len(ev) == 0:
			src.Status = "empty"
		}
		r.Sources = append(r.Sources, src)
		r.OOM = ev
		for _, e := range ev {
			if e.Kind != "limit" {
				r.OOMByProc[e.Proc]++
			}
			if e.Kind == "machine" {
				r.MachineOOM++
			}
		}
		if mi, err := o.P.Memory(); err == nil {
			r.TotalMB = mi.TotalMB
		}
		if procs, err := o.P.Procs(); err == nil {
			r.AgentBrowsers = agentBrowsers(o.P, procs)
			sort.Slice(procs, func(i, j int) bool { return procs[i].RSSMB > procs[j].RSSMB })
			for i := 0; i < len(procs) && i < 10; i++ {
				procs[i].Args = nil // name and size are enough here
				r.Top = append(r.Top, procs[i])
			}
		}
	}

	c.summarize(r)
	r.Took = math.Round(time.Since(start).Seconds()*10) / 10
	logx.Event("survey_end", logx.F{"sessions": r.Sessions, "kill_signs": r.KillSigns, "machine_oom": r.MachineOOM,
		"suggested_idle_min": r.SuggestedIdleMin, "took_s": r.Took})
	return r
}

// scanDir walks dir for *.jsonl files modified since `since`.
func scanDir(name, dir string, since time.Time, read func(string) (int, int, error), keep func(string, fs.DirEntry) bool) Source {
	src := Source{Name: name, Status: "ok"}
	if _, err := os.Stat(dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			src.Status = "empty"
			src.Error = dir + " does not exist"
			return src
		}
		src.Status, src.Error = "failed", err.Error()
		return src
	}
	var firstErr error
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			return nil
		}
		if d.IsDir() || !strings.HasSuffix(path, ".jsonl") || (keep != nil && !keep(path, d)) {
			return nil
		}
		if fi, err := d.Info(); err != nil || fi.ModTime().Before(since) {
			return nil
		}
		lines, bad, err := read(path)
		src.Files++
		src.Lines += lines
		src.Bad += bad
		if err != nil && firstErr == nil {
			firstErr = err
		}
		return nil
	})
	if err != nil && firstErr == nil {
		firstErr = err
	}
	switch {
	case src.Files == 0 && firstErr != nil:
		src.Status, src.Error = "failed", firstErr.Error()
	case src.Files == 0:
		src.Status = "empty"
	case firstErr != nil:
		src.Error = "some files could not be read: " + firstErr.Error()
	}
	return src
}

func eachLine(path string, fn func([]byte) bool) (lines, bad int, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), maxScanLen)
	for sc.Scan() {
		lines++
		if !fn(sc.Bytes()) {
			bad++
		}
	}
	if err := sc.Err(); err != nil {
		return lines, bad + 1, err
	}
	return lines, bad, nil
}

func parseT(s string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339Nano, s)
	return t, err == nil
}

// --- Claude Code ------------------------------------------------------------------

type claudeLine struct {
	Type        string `json:"type"`
	Timestamp   string `json:"timestamp"`
	SessionID   string `json:"sessionId"`
	Cwd         string `json:"cwd"`
	IsSidechain bool   `json:"isSidechain"`
	IsMeta      bool   `json:"isMeta"`
	Message     *struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

type claudePart struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
	Content   json.RawMessage `json:"content"`
}

// injected: user-role text that a person did not type.
func injected(s string) bool {
	s = strings.TrimSpace(s)
	for _, p := range []string{"<task-notification", "<system-reminder", "<local-command-stdout", "<local-command-stderr", "Caveat:", "<cross-session-message", "[Request interrupted"} {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return s == ""
}

type pendingBash struct {
	t     time.Time
	label string
	bg    bool
}

func (c *collector) claudeFile(path string) (int, int, error) {
	pending := map[string]pendingBash{}
	return eachLine(path, func(b []byte) bool {
		var l claudeLine
		if json.Unmarshal(b, &l) != nil {
			return false
		}
		if l.IsSidechain || l.SessionID == "" || l.Timestamp == "" {
			return true
		}
		t, ok := parseT(l.Timestamp)
		if !ok {
			return false
		}
		if t.Before(c.since) {
			return true
		}
		s := c.touch("claude:"+l.SessionID, l.Cwd, t)
		if l.Message == nil || len(l.Message.Content) == 0 {
			return true
		}
		var str string
		if json.Unmarshal(l.Message.Content, &str) == nil {
			if l.Type == "user" && !l.IsMeta && !injected(str) {
				s.human = append(s.human, t)
			}
			return true
		}
		var parts []claudePart
		if json.Unmarshal(l.Message.Content, &parts) != nil {
			return true
		}
		typed := false
		for _, p := range parts {
			switch {
			case l.Type == "user" && p.Type == "text" && !l.IsMeta && !injected(p.Text):
				typed = true
			case l.Type == "assistant" && p.Type == "tool_use" && p.Name == "Bash":
				var in struct {
					Command string `json:"command"`
					BG      bool   `json:"run_in_background"`
				}
				_ = json.Unmarshal(p.Input, &in)
				if in.Command == "" {
					continue
				}
				label := strings.TrimRight(runner.DeriveLabel([]string{"bash", "-c", in.Command}), ";&|")
				pending[p.ID] = pendingBash{t: t, label: label, bg: in.BG}
				if in.BG {
					c.bg++
				}
			case l.Type == "user" && p.Type == "tool_result":
				pb, ok := pending[p.ToolUseID]
				if !ok {
					continue
				}
				delete(pending, p.ToolUseID)
				cm := c.cmds[pb.label]
				if cm == nil {
					cm = &Command{Label: pb.label}
					c.cmds[pb.label] = cm
				}
				cm.Runs++
				if !pb.bg {
					d := t.Sub(pb.t).Seconds()
					if d >= longRunS {
						cm.Long++
					}
					cm.LongestS = math.Max(cm.LongestS, math.Round(d))
				}
				exit := ""
				if m := claudeExitRE.FindSubmatch(p.Content); m != nil {
					exit = string(m[1])
				}
				if !light(pb.label) && killedForMemory(exit, p.IsError, p.Content) {
					cm.KillSigns++
					c.kill(path, t, "Bash: "+pb.label)
				}
			}
		}
		if typed {
			s.human = append(s.human, t)
		}
		return true
	})
}

// --- Codex ------------------------------------------------------------------------

type codexLine struct {
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Payload   struct {
		Type    string          `json:"type"`
		ID      string          `json:"id"`
		Cwd     string          `json:"cwd"`
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
		Output  json.RawMessage `json:"output"`
	} `json:"payload"`
}

func (c *collector) codexFile(path string) (int, int, error) {
	id, cwd := "", ""
	return eachLine(path, func(b []byte) bool {
		var l codexLine
		if json.Unmarshal(b, &l) != nil {
			return false
		}
		t, ok := parseT(l.Timestamp)
		if !ok {
			return true
		}
		if l.Type == "session_meta" {
			id, cwd = l.Payload.ID, l.Payload.Cwd
		}
		if id == "" || t.Before(c.since) {
			return true
		}
		s := c.touch("codex:"+id, cwd, t)
		switch {
		case l.Type == "response_item" && l.Payload.Type == "message" && l.Payload.Role == "user":
			var parts []struct {
				Text string `json:"text"`
			}
			if json.Unmarshal(l.Payload.Content, &parts) == nil && len(parts) > 0 {
				txt := strings.TrimSpace(parts[0].Text)
				if !strings.HasPrefix(txt, "# AGENTS.md") && !strings.HasPrefix(txt, "<") && !injected(txt) {
					s.human = append(s.human, t)
				}
			}
		case l.Type == "response_item" && strings.HasSuffix(l.Payload.Type, "_call_output"):
			exit := ""
			if m := codexExitRE.FindSubmatch(l.Payload.Output); m != nil {
				exit = string(m[1])
			}
			if exit != "" && killedForMemory(exit, exit != "0", l.Payload.Output) {
				c.kill(path, t, "Codex tool output")
			}
		}
		return true
	})
}

// --- summary ----------------------------------------------------------------------

func dist(v []float64) Dist {
	if len(v) == 0 {
		return Dist{}
	}
	sort.Float64s(v)
	at := func(p float64) float64 {
		k := int(math.Ceil(p/100*float64(len(v)))) - 1
		if k < 0 {
			k = 0
		}
		return math.Round(v[k]*10) / 10
	}
	return Dist{N: len(v), P50: at(50), P75: at(75), P90: at(90), Max: math.Round(v[len(v)-1]*10) / 10}
}

func (c *collector) summarize(r *Report) {
	r.Sessions = len(c.sessions)
	var conc []float64
	perDay := map[string]int{}
	for b, ids := range c.buckets {
		n := len(ids)
		conc = append(conc, float64(n))
		day := time.Unix(b, 0).Format("2006-01-02")
		if n > perDay[day] {
			perDay[day] = n
		}
	}
	r.Concurrent = dist(conc)
	for d, n := range perDay {
		if n > r.BusiestDayMax || (n == r.BusiestDayMax && d < r.BusiestDay) {
			r.BusiestDay, r.BusiestDayMax = d, n
		}
	}

	var gaps []float64
	folders := map[string]*Folder{}
	spans := map[string][]float64{}
	for _, s := range c.sessions {
		sort.Slice(s.human, func(i, j int) bool { return s.human[i].Before(s.human[j]) })
		for i := 1; i < len(s.human); i++ {
			g := s.human[i].Sub(s.human[i-1]).Minutes()
			if g >= gapMin && g <= gapMax {
				gaps = append(gaps, g)
			}
		}
		if s.cwd == "" {
			continue
		}
		f := folders[s.cwd]
		if f == nil {
			f = &Folder{Path: s.cwd}
			folders[s.cwd] = f
		}
		f.Sessions++
		f.UserMessages += len(s.human)
		spans[s.cwd] = append(spans[s.cwd], s.last.Sub(s.first).Minutes())
	}
	r.ReturnGapsMin = dist(gaps)
	if r.ReturnGapsMin.N >= minGaps {
		r.SuggestedIdleMin = math.Round(math.Min(idleHi, math.Max(idleLo, r.ReturnGapsMin.P75))/5) * 5
	}
	for p, f := range folders {
		f.MedianSpanMin = dist(spans[p]).P50
		r.Folders = append(r.Folders, *f)
	}
	sort.Slice(r.Folders, func(i, j int) bool {
		if r.Folders[i].Sessions != r.Folders[j].Sessions {
			return r.Folders[i].Sessions > r.Folders[j].Sessions
		}
		return r.Folders[i].Path < r.Folders[j].Path
	})
	if len(r.Folders) > 10 {
		r.Folders = r.Folders[:10]
	}
	for _, cm := range c.cmds {
		if (cm.Long > 0 || cm.KillSigns > 0) && !light(cm.Label) {
			r.Commands = append(r.Commands, *cm)
		}
	}
	sort.Slice(r.Commands, func(i, j int) bool {
		a, b := r.Commands[i], r.Commands[j]
		if a.KillSigns != b.KillSigns {
			return a.KillSigns > b.KillSigns
		}
		if a.Long != b.Long {
			return a.Long > b.Long
		}
		return a.Label < b.Label
	})
	if len(r.Commands) > 15 {
		r.Commands = r.Commands[:15]
	}
	r.BackgroundRuns = c.bg
	r.KillSigns = c.kills
	r.KillExamples = c.examples
	sort.Slice(r.KillExamples, func(i, j int) bool { return r.KillExamples[i].T.Before(r.KillExamples[j].T) })
}
