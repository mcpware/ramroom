// Package hint is `ramroom hint`, the PreToolUse hook of the Claude Code
// plugin and of Codex (spec-ramd-go §16.5-16.7). It reads daemon.json,
// status.json and learned.json, prints at most one JSON answer and exits; it
// never starts the daemon, never blocks a shell command, and is silent unless
// memory is short (§15 two levels) or auto_queue rewrites a command.
package hint

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/google/shlex"

	"github.com/mcpware/ramroom/internal/config"
	"github.com/mcpware/ramroom/internal/logx"
	"github.com/mcpware/ramroom/internal/msg"
	"github.com/mcpware/ramroom/internal/runner"
	"github.com/mcpware/ramroom/internal/state"
)

// StaleAfter: daemon.json (rewritten every second by the daemon) older than
// this means no daemon is running, so there is nothing to say.
const StaleAfter = 5 * time.Second

// Level is §15's two levels plus normal.
type Level int

const (
	Normal Level = iota
	Tight        // available below floor_mb (快唔夠位)
	Danger       // the daemon's emergency, §2.1 (就爆)
)

func (l Level) String() string { return [...]string{"normal", "tight", "danger"}[l] }

// Options come from the command line and the environment.
type Options struct {
	Codex bool             // answer in the shape Codex accepts (rewrite needs "allow")
	Self  string           // absolute path of this binary (Codex rewrites use it)
	JobID string           // RAMROOM_JOB_ID: already inside a ramroom job
	Now   func() time.Time // tests
}

// Input is the part of the hook's stdin JSON we read (same for Claude and Codex).
type Input struct {
	ToolName  string         `json:"tool_name"`
	ToolInput map[string]any `json:"tool_input"`
}

type status struct {
	TotalMB float64           `json:"total_mb"`
	LimitMB float64           `json:"limit_mb"`
	Queue   []json.RawMessage `json:"queue"`
}

// TotalMB is the machine's RAM as the daemon last wrote it (0 = unknown;
// config then uses its 30 GB defaults). Lets the hook resolve floor_mb
// without asking the platform. Inside a cgroup with a limit the limit is the
// total, as for the daemon (spec-ramd-go §16.11).
func TotalMB(stateDir string) float64 {
	mb, _ := Base(stateDir)
	return mb
}

// Base is TotalMB and whether it is a cgroup limit (spec-ramd-go §16.11: the
// floor then follows the limit with smaller minimums, config.LoadLimited).
func Base(stateDir string) (float64, bool) {
	var st status
	state.ReadJSON(stateDir+string(os.PathSeparator)+"status.json", &st)
	if st.LimitMB > 0 && (st.TotalMB <= 0 || st.LimitMB < st.TotalMB) {
		return st.LimitMB, true
	}
	return st.TotalMB, false
}

// Machine is what the daemon last wrote.
type Machine struct {
	Fresh     bool
	AgeS      float64
	AvailMB   float64
	Emergency bool
	Queued    int
}

func readMachine(c *config.Config, now time.Time) Machine {
	var ds state.DaemonState
	if !state.ReadJSON(c.DaemonFile(), &ds) || ds.T == 0 {
		return Machine{AgeS: -1}
	}
	m := Machine{AgeS: math.Round((float64(now.UnixNano())/1e9-ds.T)*10) / 10, AvailMB: ds.AvailMB, Emergency: ds.Emergency}
	m.Fresh = m.AgeS >= -1 && m.AgeS <= StaleAfter.Seconds()
	var st status
	if state.ReadJSON(c.StatusFile(), &st) {
		m.Queued = len(st.Queue)
	}
	return m
}

// LevelOf: Danger = the daemon's emergency (§2.1: danger CONSECUTIVE times);
// Tight = available below floor_mb (§16.10 F).
func LevelOf(c *config.Config, m Machine) Level {
	switch {
	case !m.Fresh:
		return Normal
	case m.Emergency:
		return Danger
	case m.AvailMB < c.FloorMB:
		return Tight
	}
	return Normal
}

func gb(mb float64) string { return fmt.Sprintf("%.1f GB", mb/1024) }

// pressureLine is §16.5's one sentence.
func pressureLine(l Level, m Machine) string {
	what := msg.T("剩 "+gb(m.AvailMB), gb(m.AvailMB)+" free")
	if m.Queued > 0 {
		what += msg.T(fmt.Sprintf("，%d 個工作排緊隊", m.Queued), fmt.Sprintf(", %d jobs waiting in the queue", m.Queued))
	}
	if l == Danger {
		return msg.T("ramroom：部機記憶體就爆（"+what+"）。重嘢用 `ramroom run`，少開 worker／browser。",
			"ramroom: this machine is about to run out of memory ("+what+"). Run heavy commands with `ramroom run`; open fewer workers and browsers.")
	}
	return msg.T("ramroom：部機記憶體緊（"+what+"）。重嘢用 `ramroom run`，少開 worker／browser。",
		"ramroom: memory is tight ("+what+"). Run heavy commands with `ramroom run`; open fewer workers and browsers.")
}

type answer struct {
	Event    string         `json:"hookEventName"`
	Decision string         `json:"permissionDecision,omitempty"`
	Reason   string         `json:"permissionDecisionReason,omitempty"`
	Updated  map[string]any `json:"updatedInput,omitempty"`
	Context  string         `json:"additionalContext,omitempty"`
}

func kind(tool string) string {
	switch tool {
	case "Bash", "PowerShell":
		return "shell"
	case "Agent", "Task", "spawn_agent": // Claude's Agent (formerly Task); Codex spawn_agent
		return "agent"
	}
	return ""
}

// Run decides what the hook answers for one tool call; nil = say nothing.
func Run(c *config.Config, in []byte, o Options) []byte {
	if o.Now == nil {
		o.Now = time.Now
	}
	if fi, err := os.Stat(c.StateDir); err == nil && fi.IsDir() { // never create the state dir
		logx.SetFile(c.LogFile())
		logx.Configure(c.LogMaxMB, c.LogDetail == "full")
	}
	var inp Input
	if err := json.Unmarshal(in, &inp); err != nil {
		logx.Event("error", logx.F{"where": "hint_input", "error": err.Error(), "bytes": len(in)})
		return nil
	}
	k := kind(inp.ToolName)
	if k == "" {
		logx.Event("hint_quiet", logx.F{"why": "other_tool", "tool": inp.ToolName})
		return nil
	}
	m := readMachine(c, o.Now())
	lvl := LevelOf(c, m)
	f := logx.F{"tool": inp.ToolName, "level": lvl.String(), "available_mb": m.AvailMB, "floor_mb": c.FloorMB,
		"queued": m.Queued, "daemon_age_s": m.AgeS, "codex": o.Codex}
	a := answer{Event: "PreToolUse"}
	var notes []string

	if k == "shell" && inp.ToolName == "Bash" {
		if cmd, note := autoQueue(c, inp, o); cmd != "" {
			upd := make(map[string]any, len(inp.ToolInput))
			for key, v := range inp.ToolInput {
				upd[key] = v
			}
			upd["command"] = cmd
			a.Updated = upd
			if o.Codex { // Codex applies updatedInput only together with allow
				a.Decision = "allow"
			}
			notes = append(notes, note)
		}
	}

	switch {
	case !c.Hint:
		logx.Event("hint_quiet", withF(f, "why", "hint_off"))
	case !m.Fresh:
		logx.Event("hint_quiet", withF(f, "why", "no_daemon"))
	case lvl == Normal:
		logx.Event("hint_quiet", withF(f, "why", "normal"))
	case k == "agent" && lvl == Danger:
		a.Decision = "deny"
		a.Reason = msg.T("ramroom：部機記憶體就爆（剩 "+gb(m.AvailMB)+"），等一個工作完先開 subagent",
			"ramroom: this machine is about to run out of memory ("+gb(m.AvailMB)+" free); wait for a job to finish before starting a subagent")
		logx.Event("hint_deny", f)
	default:
		notes = append(notes, pressureLine(lvl, m))
		logx.Event("hint", f)
	}
	if a.Decision == "" && a.Updated == nil && len(notes) == 0 {
		return nil
	}
	a.Context = strings.Join(notes, "\n")
	b, _ := json.Marshal(map[string]any{"hookSpecificOutput": a})
	return b
}

func withF(f logx.F, k string, v any) logx.F {
	g := make(logx.F, len(f)+1)
	for x, y := range f {
		g[x] = y
	}
	g[k] = v
	return g
}

// autoQueue is §16.6: returns the rewritten command and the line for the AI,
// or "" when the command stays as it is.
func autoQueue(c *config.Config, inp Input, o Options) (string, string) {
	cmd, _ := inp.ToolInput["command"].(string)
	skip := func(why string, f logx.F) (string, string) {
		if f == nil {
			f = logx.F{}
		}
		f["why"] = why
		logx.Event("auto_queue_skip", f)
		return "", ""
	}
	switch {
	case !c.AutoQueue:
		return "", "" // off (default): nothing to log per command
	case strings.TrimSpace(cmd) == "":
		return skip("empty", nil)
	case o.JobID != "":
		return skip("nested", logx.F{"job": o.JobID})
	case mentionsRamroom(cmd):
		return skip("already_ramroom", nil)
	case o.Codex && runtime.GOOS == "windows": // Codex runs shell commands in PowerShell there; `bash -c` would break them
		return skip("codex_windows", nil)
	}
	label := runner.DeriveLabel([]string{"bash", "-c", cmd})
	var l state.Learned
	state.ReadJSON(c.LearnedFile(), &l) // read only: never builds it from history.jsonl here
	st := l[label]
	if label == "unknown" || st == nil || len(st.Peaks) == 0 {
		return skip("unseen", logx.F{"label": label})
	}
	p90 := state.Percentile(st.Peaks, c.PeakPctl)
	if p90 < c.AutoQueueMinMB {
		return skip("small", logx.F{"label": label, "p90_mb": p90, "min_mb": c.AutoQueueMinMB})
	}
	bin := "ramroom" // the plugin's bin/ is on the Bash tool's PATH
	if o.Codex && o.Self != "" {
		bin = quote(o.Self)
	}
	// the whole line goes in, compound commands are not split (§16.6)
	out := bin + " run --label " + quote(label) + " -- bash -c " + quote(cmd)
	logx.Event("auto_queue", logx.F{"label": label, "p90_mb": p90, "min_mb": c.AutoQueueMinMB, "codex": o.Codex,
		"command_chars": len(cmd)})
	note := msg.T("ramroom 自動將呢條（以前用過 "+gb(p90)+"）放咗入隊：而家經 `ramroom run --label "+quote(label)+"` 行，有位先開始。",
		"ramroom put this command in its queue automatically (it used "+gb(p90)+" before): it now runs through `ramroom run --label "+quote(label)+"` and starts when there is room.")
	return out, note
}

// mentionsRamroom: the line already calls ramroom somewhere.
func mentionsRamroom(cmd string) bool {
	toks, err := shlex.Split(cmd)
	if err != nil {
		toks = strings.Fields(cmd)
	}
	for _, t := range toks {
		t = strings.ReplaceAll(t, `\`, "/")
		b := strings.TrimSuffix(t[strings.LastIndex(t, "/")+1:], ".exe")
		if b == "ramroom" {
			return true
		}
	}
	return false
}

// quote makes s one word for a POSIX shell.
func quote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./=:@%+,", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
