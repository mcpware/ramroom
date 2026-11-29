package hint

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mcpware/ramroom/internal/config"
	"github.com/mcpware/ramroom/internal/msg"
	"github.com/mcpware/ramroom/internal/state"
)

var now = time.Unix(1_800_000_000, 0)

func setup(t *testing.T) *config.Config {
	msg.SetLang("yue")
	c := config.ForTest(t.TempDir())
	if err := c.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	return c
}

// machine writes daemon.json and status.json as the daemon does.
func machine(t *testing.T, c *config.Config, ageS, availMB float64, emergency bool, queued int) {
	t.Helper()
	ts := float64(now.Unix()) - ageS
	state.WriteJSON(c.DaemonFile(), state.DaemonState{T: ts, Emergency: emergency, AvailMB: availMB, PID: 1})
	q := []map[string]any{}
	for i := 0; i < queued; i++ {
		q = append(q, map[string]any{"id": "q", "need_mb": 2048})
	}
	state.WriteJSON(c.StatusFile(), map[string]any{"t": ts, "total_mb": 30720, "available_mb": availMB, "queue": q})
}

func learn(t *testing.T, c *config.Config, label string, peaks ...float64) {
	t.Helper()
	l := state.Learned{}
	state.ReadJSON(c.LearnedFile(), &l)
	l[label] = &state.LabelStat{Peaks: peaks}
	state.WriteJSON(c.LearnedFile(), l)
}

func bash(cmd string) []byte {
	b, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash",
		"tool_input": map[string]any{"command": cmd, "description": "d", "run_in_background": true}})
	return b
}

func tool(name string) []byte {
	b, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": name,
		"tool_input": map[string]any{"command": "ls", "prompt": "p"}})
	return b
}

type out struct {
	HSO struct {
		Event    string         `json:"hookEventName"`
		Decision string         `json:"permissionDecision"`
		Reason   string         `json:"permissionDecisionReason"`
		Context  string         `json:"additionalContext"`
		Updated  map[string]any `json:"updatedInput"`
	} `json:"hookSpecificOutput"`
}

func run(t *testing.T, c *config.Config, in []byte, opt Options) (string, out) {
	t.Helper()
	opt.Now = func() time.Time { return now }
	b := Run(c, in, opt)
	var o out
	if len(b) > 0 {
		if err := json.Unmarshal(b, &o); err != nil {
			t.Fatalf("not JSON: %q", b)
		}
		if o.HSO.Event != "PreToolUse" {
			t.Fatalf("hookEventName: %q", b)
		}
	}
	return string(b), o
}

// F (§16.10): normal machine: no output at all.
func TestQuietWhenNormal(t *testing.T) {
	c := setup(t)
	machine(t, c, 1, 12000, false, 3)
	for _, n := range []string{"Bash", "PowerShell", "Agent", "Task", "Read"} {
		if s, _ := run(t, c, tool(n), Options{}); s != "" {
			t.Fatalf("%s: want silence, got %q", n, s)
		}
	}
}

// The hook never starts the daemon; daemon.json older than 5 s = not running = silent.
func TestQuietWhenDaemonStale(t *testing.T) {
	c := setup(t)
	machine(t, c, 6, 500, true, 2)
	if s, _ := run(t, c, bash("go test ./..."), Options{}); s != "" {
		t.Fatalf("stale daemon: want silence, got %q", s)
	}
	os.Remove(c.DaemonFile())
	if s, _ := run(t, c, bash("go test ./..."), Options{}); s != "" {
		t.Fatalf("no daemon: want silence, got %q", s)
	}
	if _, err := os.Stat(c.SocketFile()); err == nil {
		t.Fatal("hook must not start a daemon")
	}
}

// F: available below floor = one line of context, the command untouched.
func TestTightHint(t *testing.T) {
	c := setup(t)
	machine(t, c, 1, 3174, false, 2) // floor 4096
	s, o := run(t, c, bash("go test ./..."), Options{})
	if !strings.Contains(o.HSO.Context, "部機記憶體緊（剩 3.1 GB，2 個工作排緊隊）") || !strings.Contains(o.HSO.Context, "ramroom run") {
		t.Fatalf("context: %q", s)
	}
	if o.HSO.Updated != nil || o.HSO.Decision != "" {
		t.Fatalf("hint must not change or block the command: %q", s)
	}
	machine(t, c, 1, 3174, false, 0)
	if _, o := run(t, c, tool("PowerShell"), Options{}); !strings.Contains(o.HSO.Context, "（剩 3.1 GB）") {
		t.Fatalf("PowerShell, empty queue: %q", o.HSO.Context)
	}
	msg.SetLang("en")
	defer msg.SetLang("yue")
	if _, o := run(t, c, bash("ls"), Options{}); !strings.Contains(o.HSO.Context, "memory is tight (3.1 GB free)") {
		t.Fatalf("english: %q", o.HSO.Context)
	}
}

// Danger (§2.1, the daemon's emergency): the shell line says so; still no block.
func TestDangerShellHint(t *testing.T) {
	c := setup(t)
	machine(t, c, 1, 1500, true, 1)
	s, o := run(t, c, bash("ls"), Options{})
	if !strings.Contains(o.HSO.Context, "就爆") || o.HSO.Decision != "" {
		t.Fatalf("danger shell: %q", s)
	}
}

// H (§16.7): Agent refused when about to run out; tight = allowed with the hint; normal = nothing.
func TestAgentGate(t *testing.T) {
	c := setup(t)
	for _, n := range []string{"Agent", "Task", "spawn_agent"} {
		machine(t, c, 1, 1500, true, 0)
		s, o := run(t, c, tool(n), Options{})
		if o.HSO.Decision != "deny" || !strings.Contains(o.HSO.Reason, "等一個工作完先開 subagent") {
			t.Fatalf("%s danger: %q", n, s)
		}
		machine(t, c, 1, 3000, false, 0)
		s, o = run(t, c, tool(n), Options{})
		if o.HSO.Decision != "" || !strings.Contains(o.HSO.Context, "部機記憶體緊") {
			t.Fatalf("%s tight: %q", n, s)
		}
	}
}

// hint = off: no line, no refusal (§16.7 follows hint).
func TestHintOff(t *testing.T) {
	c := setup(t)
	c.Hint = false
	machine(t, c, 1, 1500, true, 2)
	for _, n := range []string{"Bash", "Agent"} {
		if s, _ := run(t, c, tool(n), Options{}); s != "" {
			t.Fatalf("%s with hint off: %q", n, s)
		}
	}
}

// G (§16.10): auto_queue off by default: a learned 2 GB label is not rewritten.
func TestAutoQueueOffByDefault(t *testing.T) {
	c := setup(t)
	machine(t, c, 1, 12000, false, 0)
	learn(t, c, "go test", 2048, 2300)
	if s, _ := run(t, c, bash("go test ./..."), Options{}); s != "" {
		t.Fatalf("auto_queue off: %q", s)
	}
}

// G: on: a label with p90 >= 1 GB is wrapped whole, the AI is told; other fields kept.
func TestAutoQueueRewrite(t *testing.T) {
	c := setup(t)
	c.AutoQueue = true
	machine(t, c, 1, 12000, false, 0)
	learn(t, c, "go test", 2048, 2355)
	s, o := run(t, c, bash("cd x && go test ./... | tail -5"), Options{})
	want := `ramroom run --label 'go test' -- bash -c 'cd x && go test ./... | tail -5'`
	if o.HSO.Updated["command"] != want {
		t.Fatalf("rewrite: %q", s)
	}
	if o.HSO.Updated["description"] != "d" || o.HSO.Updated["run_in_background"] != true {
		t.Fatalf("other tool_input fields must be kept: %q", s)
	}
	if o.HSO.Decision != "" { // Claude: no allow, normal permission flow
		t.Fatalf("Claude rewrite must not auto-approve: %q", s)
	}
	if !strings.Contains(o.HSO.Context, "ramroom 自動將呢條（以前用過 2.3 GB）放咗入隊") {
		t.Fatalf("context: %q", o.HSO.Context)
	}
	// quotes in the command survive
	s, o = run(t, c, bash(`go test -run 'A|B' ./x`), Options{})
	if o.HSO.Updated["command"] != `ramroom run --label 'go test' -- bash -c 'go test -run '\''A|B'\'' ./x'` {
		t.Fatalf("quoting: %q", s)
	}
}

// G: Codex wants permissionDecision allow with updatedInput, and the
// absolute path of this binary (Codex has no plugin bin on PATH).
func TestAutoQueueCodex(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Codex runs PowerShell on Windows, so auto-queue leaves Codex alone there (hint.go codex_windows)")
	}
	c := setup(t)
	c.AutoQueue = true
	machine(t, c, 1, 12000, false, 0)
	learn(t, c, "make build", 4096)
	s, o := run(t, c, bash("make build"), Options{Codex: true, Self: "/opt/ramroom bin/ramroom"})
	if o.HSO.Decision != "allow" || o.HSO.Updated["command"] != `'/opt/ramroom bin/ramroom' run --label 'make build' -- bash -c 'make build'` {
		t.Fatalf("codex: %q", s)
	}
}

// G: unseen, small, nested, already ramroom, PowerShell: untouched.
func TestAutoQueueLeavesAlone(t *testing.T) {
	c := setup(t)
	c.AutoQueue = true
	machine(t, c, 1, 12000, false, 0)
	learn(t, c, "go test", 2048)
	learn(t, c, "go build", 300, 400)
	learn(t, c, "unknown", 5000)
	cases := map[string]Options{
		"cargo build":                             {},
		"go build ./...":                          {},
		"ramroom run -- go test ./..":             {},
		"cd x && ramroom run --mem 3G -- go test": {},
		"go test ./...":                           {JobID: "j-123"},
		"":                                        {},
	}
	for cmd, opt := range cases {
		if s, _ := run(t, c, bash(cmd), opt); s != "" {
			t.Fatalf("%q %+v: want untouched, got %q", cmd, opt, s)
		}
	}
	b, _ := json.Marshal(map[string]any{"tool_name": "PowerShell", "tool_input": map[string]any{"command": "go test ./..."}})
	if s, _ := run(t, c, b, Options{}); s != "" {
		t.Fatalf("PowerShell is not rewritten: %q", s)
	}
}

// G with a tight machine: rewrite plus both lines.
func TestAutoQueueAndTight(t *testing.T) {
	c := setup(t)
	c.AutoQueue = true
	machine(t, c, 1, 3000, false, 1)
	learn(t, c, "go test", 2048)
	_, o := run(t, c, bash("go test ./..."), Options{})
	if o.HSO.Updated == nil || !strings.Contains(o.HSO.Context, "放咗入隊") || !strings.Contains(o.HSO.Context, "部機記憶體緊") {
		t.Fatalf("both: %+v", o.HSO)
	}
}

// Garbage on stdin never breaks the tool call.
func TestBadInput(t *testing.T) {
	c := setup(t)
	machine(t, c, 1, 1000, true, 0)
	if s, _ := run(t, c, []byte("not json"), Options{}); s != "" {
		t.Fatalf("bad input: %q", s)
	}
}

// Every decision is logged (routine ones only with log_detail = full).
func TestLogged(t *testing.T) {
	c := setup(t)
	c.AutoQueue = true
	machine(t, c, 1, 1500, true, 0)
	learn(t, c, "go test", 2048)
	log := filepath.Join(c.StateDir, "ramroom.log")
	run(t, c, tool("Agent"), Options{})
	run(t, c, bash("go test ./..."), Options{})
	b, _ := os.ReadFile(log)
	for _, ev := range []string{`"event":"hint_deny"`, `"event":"auto_queue"`, `"p90_mb":2048`} {
		if !strings.Contains(string(b), ev) {
			t.Fatalf("log lacks %s:\n%s", ev, b)
		}
	}
}

// spec-ramd-go §16.11: inside a cgroup with a limit the hook takes the floor from the limit.
func TestTotalMBUsesCgroupLimit(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "status.json"), []byte(`{"total_mb":30720,"limit_mb":2048}`), 0o644)
	if got := TotalMB(dir); got != 2048 {
		t.Fatalf("limited: %v", got)
	}
	os.WriteFile(filepath.Join(dir, "status.json"), []byte(`{"total_mb":30720}`), 0o644)
	if got := TotalMB(dir); got != 30720 {
		t.Fatalf("unlimited: %v", got)
	}
}
