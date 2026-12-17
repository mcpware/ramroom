// Package sessions knows about Claude Code sessions: who started a job
// (spec-ramd §3.3), which sessions are idle and may be reaped when memory runs
// out (§4 step 2), and how to bring a reaped one back (§6, spec-ramd-go §6.2).
//
// It reads ~/.claude/sessions/<pid>.json and the session transcripts. Neither
// is a public Claude Code API (spec-ramd-go §10); anything unreadable is
// treated as "unknown", never as an error.
package sessions

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/mcpware/ramroom/internal/msg"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mcpware/ramroom/internal/config"
	"github.com/mcpware/ramroom/internal/logx"
	"github.com/mcpware/ramroom/internal/plat"
)

// File is ~/.claude/sessions/<pid>.json (only the fields ramroom uses).
type File struct {
	PID             int     `json:"pid"`
	SessionID       string  `json:"sessionId"`
	Name            string  `json:"name"`
	Cwd             string  `json:"cwd"`
	Tmux            string  `json:"tmux"`
	Status          string  `json:"status"`
	StatusUpdatedAt float64 `json:"statusUpdatedAt"`
	StartedAt       float64 `json:"startedAt"`
	ProcStart       any     `json:"procStart"`
}

// Session is a live Claude session with the facts the ladder needs.
type Session struct {
	WhyNot        string   `json:"why_not,omitempty"` // recorded by the observed daemon
	PID           int      `json:"pid"`
	Start         uint64   `json:"start"`
	Name          string   `json:"name"`
	PeerName      string   `json:"peer_name"`
	RemoteControl bool     `json:"remote_control"`
	RCName        string   `json:"rc_name"`
	SessionID     string   `json:"sessionId"`
	Cwd           string   `json:"cwd"`
	Tmux          string   `json:"tmux"`
	Status        string   `json:"status"`
	StatusAgeMin  float64  `json:"status_age_min"`
	TalkAgeMin    float64  `json:"talk_age_min"`
	PeerAgeMin    *float64 `json:"peer_age_min"`
	Holding       []string `json:"holding"`
	MB            float64  `json:"mb"`
}

// Tracker caches transcript scans between daemon ticks (only new bytes are read).
type Tracker struct {
	C     *config.Config
	P     plat.Platform
	Now   func() time.Time
	mu    sync.Mutex
	scans map[string]*scanState
	paths map[string]string
}

type scanState struct {
	offset    int64
	lastHuman float64
	lastPeer  float64
}

// NewTracker returns a Tracker.
func NewTracker(c *config.Config, p plat.Platform) *Tracker {
	return &Tracker{C: c, P: p, Now: time.Now, scans: map[string]*scanState{}, paths: map[string]string{}}
}

// --- process helpers -------------------------------------------------------------------------

// ProgramNames: basenames of the first two argv words ("node /x/bin/codex exec" → node, codex).
func ProgramNames(args []string, name string) map[string]bool {
	out := map[string]bool{}
	for i, a := range args {
		if i >= 2 {
			break
		}
		b := filepath.Base(strings.ReplaceAll(a, `\`, "/"))
		out[strings.TrimSuffix(strings.ToLower(b), ".exe")] = true
	}
	if len(args) == 0 && name != "" {
		out[strings.TrimSuffix(strings.ToLower(name), ".exe")] = true
	}
	return out
}

// RemoteControl: (has --remote-control, its name) from a claude argv.
func RemoteControl(args []string) (bool, string) {
	for i, a := range args {
		if a == "--remote-control" {
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				return true, args[i+1]
			}
			return true, ""
		}
		if strings.HasPrefix(a, "--remote-control=") {
			return true, strings.TrimPrefix(a, "--remote-control=")
		}
	}
	return false, ""
}

func (t *Tracker) readFile(pid int) (*File, bool) {
	b, err := os.ReadFile(filepath.Join(t.C.ClaudeSessionsDir, strconv.Itoa(pid)+".json"))
	if err != nil {
		return nil, false
	}
	var f File
	if json.Unmarshal(b, &f) != nil {
		return nil, false
	}
	return &f, true
}

// NameOfPID is the session name of the Claude process pid, "" if unknown.
func (t *Tracker) NameOfPID(pid int) string {
	if f, ok := t.readFile(pid); ok {
		return f.Name
	}
	return ""
}

// Owner walks up the parent chain from pid; the first Claude or Codex process
// decides (spec-ramd §3.3). Re-parented background jobs fall back to the env
// variables Claude/Codex export to every shell (11-21 fix).
func (t *Tracker) Owner(procs []plat.Proc, pid int, env func(string) string) string {
	if t.C.TestOwner != "" {
		return t.C.TestOwner
	}
	by := map[int]plat.Proc{}
	for _, p := range procs {
		by[p.PID] = p
	}
	p := pid
	for i := 0; i < 64 && p > 1; i++ {
		pr, ok := by[p]
		if !ok {
			break
		}
		prog := ProgramNames(pr.Args, pr.Name)
		if prog["claude"] {
			if n := t.NameOfPID(p); n != "" {
				return n
			}
			return fmt.Sprintf("claude-%d", p)
		}
		if prog["codex"] {
			return fmt.Sprintf("codex-%d", p)
		}
		p = pr.PPID
	}
	if cpid := env("CLAUDE_PID"); cpid != "" {
		if n, err := strconv.Atoi(cpid); err == nil {
			if name := t.NameOfPID(n); name != "" {
				return name
			}
			return "claude-" + cpid
		}
	}
	if env("CLAUDECODE") != "" || env("CLAUDE_CODE_SESSION_ID") != "" {
		id := env("CLAUDE_CODE_SESSION_ID")
		if id == "" {
			id = "unknown"
		}
		return "claude-" + first(id, 8)
	}
	if id := firstNonEmpty(env("CODEX_SESSION_ID"), env("CODEX_THREAD_ID")); id != "" {
		return "codex-" + first(id, 8)
	}
	if env("INVOCATION_ID") != "" { // started from a systemd service, not a person's terminal
		return "service"
	}
	return "human"
}

// SessionOfAncestor finds the Claude session id of the nearest Claude
// ancestor of pid (for `ramroom watch` when the monitor has no env var).
func (t *Tracker) SessionOfAncestor(procs []plat.Proc, pid int) string {
	by := map[int]plat.Proc{}
	for _, p := range procs {
		by[p.PID] = p
	}
	p := pid
	for i := 0; i < 64 && p > 1; i++ {
		pr, ok := by[p]
		if !ok {
			return ""
		}
		if ProgramNames(pr.Args, pr.Name)["claude"] {
			if f, ok := t.readFile(p); ok {
				return f.SessionID
			}
		}
		p = pr.PPID
	}
	return ""
}

func first(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}

// --- transcripts -------------------------------------------------------------------------------

type entry struct {
	Type          string          `json:"type"`
	Timestamp     string          `json:"timestamp"`
	IsMeta        bool            `json:"isMeta"`
	ToolUseResult json.RawMessage `json:"toolUseResult"`
	Origin        json.RawMessage `json:"origin"`
	Message       struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

type part struct {
	Type string `json:"type"`
	Text string `json:"text"`
	Name string `json:"name"`
}

func contentParts(raw json.RawMessage) (str string, parts []part, isStr bool) {
	if len(raw) == 0 {
		return "", nil, false
	}
	if raw[0] == '"' {
		json.Unmarshal(raw, &str)
		return str, nil, true
	}
	json.Unmarshal(raw, &parts)
	return "", parts, false
}

// IsHuman: a message the person typed (not a tool result, not a peer/system injection).
func IsHuman(e *entry) bool {
	if e.Type != "user" || len(e.ToolUseResult) > 0 || e.IsMeta {
		return false
	}
	if len(e.Origin) > 0 && e.Origin[0] == '{' {
		var o struct {
			Kind string `json:"kind"`
		}
		json.Unmarshal(e.Origin, &o)
		return o.Kind == "human"
	}
	s, parts, isStr := contentParts(e.Message.Content)
	if isStr {
		return !strings.HasPrefix(strings.TrimLeft(s, " \t\n"), "<")
	}
	var texts []string
	for _, p := range parts {
		if p.Type == "tool_result" {
			return false
		}
		if p.Type == "text" {
			texts = append(texts, p.Text)
		}
	}
	return len(texts) > 0 && !strings.HasPrefix(strings.TrimLeft(texts[0], " \t\n"), "<")
}

// IsPeer: coordination traffic, a message from another session arriving or a
// SendMessage going out (spec-ramd-go §4): orchestrated sessions
// may receive work through peers, so this counts as activity.
func IsPeer(e *entry) bool {
	s, parts, isStr := contentParts(e.Message.Content)
	switch e.Type {
	case "user":
		if isStr {
			return strings.Contains(s, "<cross-session-message") || strings.Contains(s, "<agent-message")
		}
		for _, p := range parts {
			if p.Type == "text" && (strings.Contains(p.Text, "<cross-session-message") || strings.Contains(p.Text, "<agent-message")) {
				return true
			}
		}
	case "assistant":
		for _, p := range parts {
			if p.Type == "tool_use" && p.Name == "SendMessage" {
				return true
			}
		}
	}
	return false
}

func parseTS(s string) float64 {
	tm, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return 0
	}
	return float64(tm.UnixNano()) / 1e9
}

func (t *Tracker) transcript(sessionID string) string {
	if p, ok := t.paths[sessionID]; ok {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	m, _ := filepath.Glob(filepath.Join(t.C.ClaudeProjectsDir, "*", sessionID+".jsonl"))
	if len(m) == 0 {
		return ""
	}
	t.paths[sessionID] = m[0]
	return m[0]
}

// lastTalk returns the last human and peer message times (0 = none seen).
// Only bytes appended since the previous call are read; the first call reads
// the last TailBytes.
func (t *Tracker) lastTalk(path string) (human, peer float64) {
	st, ok := t.scans[path]
	if !ok {
		st = &scanState{offset: -1}
		t.scans[path] = st
	}
	fi, err := os.Stat(path)
	if err != nil {
		return st.lastHuman, st.lastPeer
	}
	size := fi.Size()
	start := st.offset
	if start < 0 || start > size {
		start = size - t.C.TailBytes
		if start < 0 {
			start = 0
		}
	}
	if start == size {
		return st.lastHuman, st.lastPeer
	}
	f, err := os.Open(path)
	if err != nil {
		return st.lastHuman, st.lastPeer
	}
	defer f.Close()
	f.Seek(start, io.SeekStart)
	data, _ := io.ReadAll(f)
	end := bytes.LastIndexByte(data, '\n')
	if end < 0 {
		return st.lastHuman, st.lastPeer
	}
	sc := bufio.NewScanner(bytes.NewReader(data[:end+1]))
	sc.Buffer(make([]byte, 1<<20), 1<<26)
	for sc.Scan() {
		var e entry
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		if IsHuman(&e) {
			if ts := parseTS(e.Timestamp); ts > st.lastHuman {
				st.lastHuman = ts
			}
		} else if IsPeer(&e) {
			if ts := parseTS(e.Timestamp); ts > st.lastPeer {
				st.lastPeer = ts
			}
		}
	}
	st.offset = start + int64(end) + 1
	return st.lastHuman, st.lastPeer
}

// --- listing -----------------------------------------------------------------------------------

func (t *Tracker) isSidecar(args []string) bool {
	cmd := strings.Join(args, " ")
	for _, p := range t.C.SidecarPatterns {
		if strings.Contains(cmd, p) {
			return true
		}
	}
	return false
}

func procStartMatches(platName string, fileVal any, start uint64) bool {
	if fileVal == nil || !strings.HasPrefix(platName, "linux") {
		return true // procStart's format is only known on Linux (= /proc starttime)
	}
	var s string
	switch v := fileVal.(type) {
	case string:
		s = v
	case float64:
		s = strconv.FormatUint(uint64(v), 10)
	default:
		return true
	}
	return s == strconv.FormatUint(start, 10)
}

// List returns every live Claude session.
func (t *Tracker) List(procs []plat.Proc) []Session {
	t.mu.Lock()
	defer t.mu.Unlock()
	by := map[int]plat.Proc{}
	kids := map[int][]int{}
	for _, p := range procs {
		by[p.PID] = p
		kids[p.PPID] = append(kids[p.PPID], p.PID)
	}
	now := float64(t.Now().UnixNano()) / 1e9
	m, _ := filepath.Glob(filepath.Join(t.C.ClaudeSessionsDir, "*.json"))
	var out []Session
	for _, fp := range m {
		var f File
		if !readJSON(fp, &f) || f.PID == 0 {
			continue
		}
		pr, ok := by[f.PID]
		if !ok || !procStartMatches(t.P.Name(), f.ProcStart, pr.Start) {
			continue // dead, or pid reused by another program
		}
		if !ProgramNames(pr.Args, pr.Name)["claude"] {
			continue
		}
		var human, peer float64
		if tp := t.transcript(f.SessionID); tp != "" {
			human, peer = t.lastTalk(tp)
		}
		statusAge := (now*1000 - orNow(f.StatusUpdatedAt, now)) / 60000
		var talkAge float64
		if human > 0 {
			talkAge = (now - human) / 60
		} else {
			talkAge = (now*1000 - orNow(f.StartedAt, now)) / 60000
		}
		var peerAge *float64
		if peer > 0 {
			v := round1((now - peer) / 60)
			peerAge = &v
		}
		var holding []string
		for _, k := range kids[f.PID] {
			if kp, ok := by[k]; ok && !t.isSidecar(kp.Args) {
				holding = append(holding, trunc(strings.Join(kp.Args, " "), 120))
			}
		}
		mb := 0.0
		todo := []int{f.PID}
		for len(todo) > 0 {
			p := todo[len(todo)-1]
			todo = todo[:len(todo)-1]
			mb += by[p].RSSMB
			todo = append(todo, kids[p]...)
		}
		rc, rcName := RemoteControl(pr.Args)
		name := firstNonEmpty(rcName, f.Name, fmt.Sprintf("claude-%d", f.PID))
		out = append(out, Session{PID: f.PID, Start: pr.Start, Name: name, PeerName: f.Name, RemoteControl: rc,
			RCName: rcName, SessionID: f.SessionID, Cwd: f.Cwd, Tmux: f.Tmux, Status: f.Status,
			StatusAgeMin: round1(statusAge), TalkAgeMin: round1(talkAge), PeerAgeMin: peerAge, Holding: holding,
			MB: float64(int(mb))})
	}
	return out
}

func orNow(ms float64, now float64) float64 {
	if ms == 0 {
		return now * 1000
	}
	return ms
}

func round1(x float64) float64 { return float64(int(x*10+0.5)) / 10 }

func trunc(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func readJSON(p string, v any) bool {
	b, err := os.ReadFile(p)
	return err == nil && json.Unmarshal(b, v) == nil
}

// IsDaily: named in DailySessionNames, or opened inside a DailyDirs folder (spec-ramd-go §4).
func (t *Tracker) IsDaily(s Session) bool {
	for _, n := range t.C.DailySessionNames {
		if s.Name == n || s.RCName == n {
			return true
		}
	}
	return InDirs(s.Cwd, t.C.DailyDirs)
}

// InDirs: cwd equals or is inside one of dirs.
func InDirs(cwd string, dirs []string) bool {
	if cwd == "" {
		return false
	}
	here := resolve(cwd)
	for _, d := range dirs {
		d = resolve(d)
		if here == d || strings.HasPrefix(here, d+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func resolve(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	if a, err := filepath.Abs(p); err == nil {
		p = a
	}
	return filepath.Clean(p)
}

// Reapable returns "" if the session may be killed now, else why not (spec-ramd §4 step 2).
func (t *Tracker) Reapable(s Session) string {
	if s.WhyNot != "" {
		return s.WhyNot
	}
	if s.Status != "idle" {
		return "status=" + s.Status
	}
	if s.StatusAgeMin < t.C.SessionIdleMin {
		return fmt.Sprintf(msg.T("idle 得 %.0f 分鐘（< %.0f）", "idle for only %.0f min (< %.0f)"), s.StatusAgeMin, t.C.SessionIdleMin)
	}
	if s.TalkAgeMin < t.C.SessionTalkMin {
		return fmt.Sprintf(msg.T("%.0f 分鐘前先有人同佢講過嘢（< %.0f）", "someone talked to it %.0f min ago (< %.0f)"), s.TalkAgeMin, t.C.SessionTalkMin)
	}
	if s.PeerAgeMin != nil && *s.PeerAgeMin < t.C.SessionPeerMin {
		return fmt.Sprintf(msg.T("%.0f 分鐘前仲有 session 之間嘅訊息（< %.0f）", "a message between sessions %.0f min ago (< %.0f)"), *s.PeerAgeMin, t.C.SessionPeerMin)
	}
	if len(s.Holding) > 0 {
		h := s.Holding
		if len(h) > 3 {
			h = h[:3]
		}
		short := make([]string, len(h))
		for i, x := range h {
			short[i] = trunc(x, 60)
		}
		return msg.T("揸住嘢：", "still running: ") + strings.Join(short, "; ")
	}
	return ""
}

// --- reap / resume -------------------------------------------------------------------------------

// Killed is one line of killed_sessions.jsonl.
type Killed struct {
	Agent         string  `json:"agent,omitempty"`
	T             float64 `json:"t"`
	SessionID     string  `json:"sessionId"`
	Name          string  `json:"name"`
	PeerName      string  `json:"peer_name"`
	RemoteControl *bool   `json:"remote_control"`
	RCName        string  `json:"rc_name"`
	Cwd           string  `json:"cwd"`
	Tmux          string  `json:"tmux"`
	PID           int     `json:"pid"`
	MB            float64 `json:"mb"`
	TalkAgeMin    float64 `json:"talk_age_min"`
	StatusAgeMin  float64 `json:"status_age_min"`
	Reason        string  `json:"reason"`
	Signal        string  `json:"signal"`
	Resumed       bool    `json:"resumed"`
	ResumedAt     float64 `json:"resumed_at,omitempty"`
}

func (t *Tracker) appendKilled(k Killed) error {
	if err := t.C.EnsureDirs(); err != nil {
		return err
	}
	f, err := os.OpenFile(t.C.KilledFile(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	b, _ := json.Marshal(k)
	_, err = f.Write(append(b, '\n'))
	return err
}

// Reap kills a session. hard=true (an emergency): kill straight away, because
// a gracefully stopped Claude runs its SessionEnd hooks, which can use more
// memory than the session frees (measured 1.1 GB, 2026-11-16). The transcript
// is already on disk, so resume loses nothing. The record is written before
// the kill so it is never lost.
func (t *Tracker) Reap(s Session, reason string, dryRun, hard bool) error {
	rc := s.RemoteControl
	sig := "TERM"
	if hard {
		sig = "KILL"
	}
	k := Killed{T: float64(t.Now().UnixNano()) / 1e9, SessionID: s.SessionID, Name: s.Name, PeerName: s.PeerName,
		RemoteControl: &rc, RCName: s.RCName, Cwd: s.Cwd, Tmux: s.Tmux, PID: s.PID, MB: s.MB, TalkAgeMin: s.TalkAgeMin,
		StatusAgeMin: s.StatusAgeMin, Reason: reason, Signal: sig}
	logx.Event("reap_session", logx.F{"dry_run": dryRun, "name": s.Name, "sessionId": s.SessionID, "pid": s.PID,
		"mb": s.MB, "reason": reason, "signal": sig})
	if dryRun {
		return nil
	}
	if err := t.appendKilled(k); err != nil {
		return fmt.Errorf("cannot record reaped session (not killing it): %w", err)
	}
	if err := t.P.StopProc(s.PID, s.Start, hard); err != nil {
		return err
	}
	if hard {
		return nil
	}
	deadline := time.Now().Add(t.C.SessionTermGrace) // real time: this is a wait, not a decision
	for time.Now().Before(deadline) && t.P.ProcAlive(s.PID, s.Start) {
		time.Sleep(500 * time.Millisecond)
	}
	if t.P.ProcAlive(s.PID, s.Start) {
		logx.Event("reap_session_sigkill", logx.F{"pid": s.PID, "name": s.Name})
		return t.P.StopProc(s.PID, s.Start, true)
	}
	return nil
}

// KilledSessions: latest record per session id; resumed ones only if asked.
func (t *Tracker) KilledSessions(includeResumed bool) []Killed {
	f, err := os.Open(t.C.KilledFile())
	if err != nil {
		return nil
	}
	defer f.Close()
	latest := map[string]Killed{}
	var order []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		var k Killed
		if json.Unmarshal(sc.Bytes(), &k) != nil || k.SessionID == "" {
			continue
		}
		if _, seen := latest[k.SessionID]; !seen {
			order = append(order, k.SessionID)
		}
		latest[k.SessionID] = k
	}
	var out []Killed
	for _, id := range order {
		if k := latest[id]; includeResumed || !k.Resumed {
			out = append(out, k)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].T < out[j].T })
	return out
}

// TranscriptUpdated reports activity since the session was closed, including a manual resume.
func (t *Tracker) TranscriptUpdated(k Killed) bool {
	path := t.transcript(k.SessionID)
	if path == "" {
		return false
	}
	fi, err := os.Stat(path)
	return err == nil && float64(fi.ModTime().UnixNano())/1e9 > k.T
}

// ResumeArgv is the command that reopens a reaped session (spec-ramd §6).
func ResumeArgv(k Killed) []string {
	if k.Agent == "codex" {
		return []string{"codex", "resume", k.SessionID}
	}
	argv := []string{"claude", "--resume", k.SessionID}
	rc := k.RemoteControl == nil || *k.RemoteControl // records from before the field existed: assume remote control
	if rc {
		argv = append(argv, "--remote-control")
		if k.RCName != "" {
			argv = append(argv, k.RCName)
		}
	}
	return append(argv, "--permission-mode", "bypassPermissions")
}

// Resume reopens k in a terminal and marks it resumed. If no terminal can be
// opened, it returns the command for the person to run (spec-ramd-go §6.2).
func (t *Tracker) Resume(k Killed, dryRun bool) (where string, manual string, err error) {
	argv := ResumeArgv(k)
	cwd := k.Cwd
	if cwd == "" {
		cwd, _ = os.UserHomeDir()
	}
	tmuxSession := strings.SplitN(k.Tmux, ":", 2)[0]
	logx.Event("resume_session", logx.F{"dry_run": dryRun, "name": k.Name, "sessionId": k.SessionID, "argv": argv})
	if dryRun {
		return "", fmt.Sprintf("cd %q && %s", cwd, strings.Join(argv, " ")), nil
	}
	where, err = t.P.OpenTerminal(k.Name, tmuxSession, cwd, argv)
	if err != nil {
		logx.Event("error", logx.F{"where": "resume", "name": k.Name, "error": err.Error()})
		return "", fmt.Sprintf("cd %q && %s", cwd, strings.Join(argv, " ")), err
	}
	k.Resumed = true
	k.ResumedAt = float64(t.Now().UnixNano()) / 1e9
	return where, "", t.appendKilled(k)
}
