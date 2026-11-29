package survey

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mcpware/ramroom/internal/plat"
)

var t0 = time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)

func ts(min float64) string {
	return t0.Add(time.Duration(min * float64(time.Minute))).Format(time.RFC3339Nano)
}

func line(v map[string]any) string { b, _ := json.Marshal(v); return string(b) }

func write(t *testing.T, path string, lines ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func claudeUser(min float64, sid, cwd string, content any, extra map[string]any) string {
	m := map[string]any{"type": "user", "timestamp": ts(min), "sessionId": sid, "cwd": cwd, "message": map[string]any{"role": "user", "content": content}}
	for k, v := range extra {
		m[k] = v
	}
	return line(m)
}

func claudeBash(min float64, sid, cwd, id, cmd string, bg bool) string {
	return line(map[string]any{"type": "assistant", "timestamp": ts(min), "sessionId": sid, "cwd": cwd,
		"message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": id, "name": "Bash",
			"input": map[string]any{"command": cmd, "run_in_background": bg}}}}})
}

func claudeResult(min float64, sid, cwd, id, out string, isErr bool) string {
	return claudeUser(min, sid, cwd, []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": out, "is_error": isErr}}, nil)
}

func setup(t *testing.T) (claude, codex string) {
	dir := t.TempDir()
	claude, codex = filepath.Join(dir, "claude"), filepath.Join(dir, "codex")
	a, cwdA := "sess-a", "/work/a"
	write(t, filepath.Join(claude, "-work-a", a+".jsonl"),
		claudeUser(0, a, cwdA, "start the training", nil),
		claudeBash(1, a, cwdA, "b1", "cd /work/a && python3 train.py --epochs 3", false),
		claudeResult(5, a, cwdA, "b1", "Exit code 137\nKilled", true), // 4 min, killed
		claudeBash(6, a, cwdA, "b2", "grep -r Killed logs/", false),
		claudeResult(6.1, a, cwdA, "b2", "logs/x: Killed process 12", false), // success: not a kill
		claudeBash(6.2, a, cwdA, "b4", "sed -n 1p big.txt", false),
		claudeResult(6.3, a, cwdA, "b4", "Exit code 137", true), // a light tool: not counted
		claudeBash(6.4, a, cwdA, "b5", "$D --fast", false),
		claudeResult(9.5, a, cwdA, "b5", "ok", false), // long, but a variable is not a command name
		claudeBash(7, a, cwdA, "b3", "python3 serve.py", true),
		claudeResult(7.1, a, cwdA, "b3", "started", false),
		claudeUser(8, a, cwdA, "<task-notification>done</task-notification>", nil), // injected, not typed
		claudeUser(30, a, cwdA, []any{map[string]any{"type": "text", "text": "how did it go?"}}, nil),
		claudeUser(120, a, cwdA, "and now?", nil),
		claudeUser(121, a, cwdA, "meta", map[string]any{"isMeta": true}),
		claudeUser(122, a, cwdA, "side", map[string]any{"isSidechain": true}),
		`{not json`,
	)
	// a subagent transcript one level deeper is not read
	write(t, filepath.Join(claude, "-work-a", a, "subagents", "x.jsonl"), claudeUser(3, "sub", cwdA, "sub hello", nil))
	// an old file outside the window is not read
	old := filepath.Join(claude, "-work-old", "old.jsonl")
	write(t, old, claudeUser(-60*24*40, "old", "/old", "hello", nil))
	_ = os.Chtimes(old, t0.AddDate(0, 0, -40), t0.AddDate(0, 0, -40))

	b := "sess-b"
	write(t, filepath.Join(codex, "2026", "11", "20", "rollout-b.jsonl"),
		line(map[string]any{"timestamp": ts(2), "type": "session_meta", "payload": map[string]any{"id": b, "cwd": "/work/b"}}),
		line(map[string]any{"timestamp": ts(2.1), "type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"text": "# AGENTS.md instructions"}}}}),
		line(map[string]any{"timestamp": ts(3), "type": "response_item", "payload": map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"text": "build it"}}}}),
		line(map[string]any{"timestamp": ts(4), "type": "response_item", "payload": map[string]any{"type": "custom_tool_call_output", "output": `{"exit_code":137,"output":""}`}}),
		line(map[string]any{"timestamp": ts(4.5), "type": "response_item", "payload": map[string]any{"type": "custom_tool_call_output", "output": `{"exit_code":0,"output":"out of memory is mentioned in docs"}`}}),
	)
	return claude, codex
}

func TestSurveyCounts(t *testing.T) {
	claude, codex := setup(t)
	f := plat.NewFake()
	f.Mem.TotalMB = 16384
	f.OOM = []plat.OOMEvent{
		{T: t0, Proc: "python3", MB: 9000, Kind: "machine"},
		{T: t0, Proc: "node", Kind: "limit"},
		{T: t0.AddDate(0, 0, -30), Proc: "ancient", Kind: "machine"}, // before the window
	}
	r := Run(Options{Days: 21, ClaudeDir: claude, CodexDir: codex, Now: t0.Add(24 * time.Hour), P: f})

	src := map[string]Source{}
	for _, s := range r.Sources {
		src[s.Name] = s
	}
	if s := src["claude"]; s.Status != "ok" || s.Files != 1 || s.Bad != 1 {
		t.Fatalf("claude source %+v (want 1 file: no subagent, no old file; 1 bad line)", s)
	}
	if s := src["codex"]; s.Status != "ok" || s.Files != 1 {
		t.Fatalf("codex source %+v", s)
	}
	if s := src["system-oom-log"]; s.Status != "ok" || s.Lines != 2 {
		t.Fatalf("oom source %+v", s)
	}
	if r.Sessions != 2 {
		t.Fatalf("sessions = %d, want 2 (sidechain and subagent lines not counted)", r.Sessions)
	}
	if r.Concurrent.Max != 2 {
		t.Fatalf("max concurrent = %v, want 2 (a and b both active 10:00-10:10)", r.Concurrent.Max)
	}
	// a: typed at 0, 30, 120 (the notification, meta and sidechain lines are not typed) -> gaps 30, 90
	if g := r.ReturnGapsMin; g.N != 2 || g.Max != 90 {
		t.Fatalf("gaps %+v, want 2 gaps, max 90", g)
	}
	if r.SuggestedIdleMin != 0 {
		t.Fatalf("suggested %v with only 2 gaps, want 0", r.SuggestedIdleMin)
	}
	if r.KillSigns != 2 {
		t.Fatalf("kill signs = %d, want 2 (train.py exit 137, codex exit_code 137; not the grep, not the exit-0 codex output)", r.KillSigns)
	}
	if len(r.Commands) != 1 || r.Commands[0].Label != "train.py" || r.Commands[0].Long != 1 || r.Commands[0].KillSigns != 1 {
		t.Fatalf("commands %+v, want train.py once, long, killed (grep is a light tool; serve.py ran in the background)", r.Commands)
	}
	if r.BackgroundRuns != 1 {
		t.Fatalf("background = %d", r.BackgroundRuns)
	}
	if r.MachineOOM != 1 || r.OOMByProc["python3"] != 1 || r.OOMByProc["node"] != 0 {
		t.Fatalf("oom machine=%d byProc=%v (limit kills are not machine kills)", r.MachineOOM, r.OOMByProc)
	}
	if r.TotalMB != 16384 {
		t.Fatalf("total %v", r.TotalMB)
	}
	if len(r.Folders) != 2 || r.Folders[0].Path != "/work/a" && r.Folders[0].Path != "/work/b" {
		t.Fatalf("folders %+v", r.Folders)
	}
}

// p75 of the gaps, kept within 30-240 and rounded to 5 minutes, once there are >= 20.
func TestSuggestedIdle(t *testing.T) {
	for _, c := range []struct {
		gap  float64
		want float64
	}{{100, 100}, {12, 30}, {600, 240}, {93, 95}} {
		dir := t.TempDir()
		var lines []string
		for i := 0; i <= 25; i++ {
			lines = append(lines, claudeUser(float64(i)*c.gap, "s", "/w", "hi", nil))
		}
		write(t, filepath.Join(dir, "p", "s.jsonl"), lines...)
		r := Run(Options{Days: 21, ClaudeDir: dir, CodexDir: filepath.Join(dir, "none"), Now: t0})
		if r.SuggestedIdleMin != c.want {
			t.Errorf("gap %v: suggested %v, want %v", c.gap, r.SuggestedIdleMin, c.want)
		}
	}
}

// A missing folder is empty, not a failure; an unreadable one is a failure with its error.
func TestSourceStatus(t *testing.T) {
	dir := t.TempDir()
	f := plat.NewFake()
	f.OOMErr = errors.New("journalctl: permission denied")
	r := Run(Options{Days: 21, ClaudeDir: filepath.Join(dir, "nope"), CodexDir: filepath.Join(dir, "nope2"), Now: t0, P: f})
	for _, s := range r.Sources {
		want := "empty"
		if s.Name == "system-oom-log" {
			want = "failed"
		}
		if s.Status != want {
			t.Errorf("%s: status %q, want %q (%+v)", s.Name, s.Status, want, s)
		}
	}
	f.OOMErr = plat.ErrUnsupported
	r = Run(Options{Days: 21, ClaudeDir: dir, CodexDir: dir, Now: t0, P: f})
	if s := r.Sources[2]; s.Status != "skipped" {
		t.Errorf("unsupported OOM log: %+v, want skipped", s)
	}
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return // permissions below do not stop root, and Windows has no chmod 000
	}
	locked := filepath.Join(dir, "locked")
	write(t, filepath.Join(locked, "p", "s.jsonl"), claudeUser(0, "s", "/w", "hi", nil))
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(locked, 0o755)
	r = Run(Options{Days: 21, ClaudeDir: locked, CodexDir: dir, Now: t0})
	if s := r.Sources[0]; s.Status != "failed" || s.Error == "" {
		t.Errorf("unreadable folder: %+v, want failed with the error", s)
	}
}

// Point 9: a browser an AI drives is listed with its whole tree; the user's
// own Chrome and a non-browser with --headless are not.
func TestAgentBrowsers(t *testing.T) {
	f := plat.NewFake()
	f.Proc = []plat.Proc{
		{PID: 10, PPID: 1, Name: "chrome", Args: []string{"chrome", "--remote-debugging-port=9223"}, RSSMB: 500},
		{PID: 11, PPID: 10, Name: "chrome", Args: []string{"chrome", "--type=renderer"}, RSSMB: 1200},
		{PID: 12, PPID: 11, Name: "chrome", Args: []string{"chrome", "--type=utility"}, RSSMB: 300},
		{PID: 20, PPID: 1, Name: "chrome", Args: []string{"chrome"}, RSSMB: 2000},
		{PID: 30, PPID: 1, Name: "wkhtmltopdf", Args: []string{"wkhtmltopdf", "--headless"}, RSSMB: 100},
	}
	got := agentBrowsers(f, f.Proc)
	if len(got) != 1 || got[0].PID != 10 || got[0].TreeMB != 2000 || got[0].Marker != "--remote-debugging-port" {
		t.Fatalf("%+v, want only pid 10 with 500+1200+300 MB", got)
	}
}
