//go:build e2e

package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func (e *env) hint(input string, args ...string) string {
	e.t.Helper()
	c := exec.Command(bin, append([]string{"hint"}, args...)...)
	c.Env = e.vars
	c.Stdin = strings.NewReader(input)
	out, err := c.Output()
	if err != nil {
		e.t.Fatalf("hint must exit 0: %v %s", err, out)
	}
	return string(out)
}

func hookIn(tool, cmd string) string {
	b, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": tool,
		"tool_input": map[string]any{"command": cmd, "prompt": "x"}})
	return string(b)
}

func (e *env) waitAvail(t *testing.T, mb float64, emergency bool) {
	waitFor(t, "daemon.json", 10*time.Second, func() bool {
		var ds struct {
			Avail     float64 `json:"available_mb"`
			Emergency bool    `json:"emergency"`
		}
		b, _ := os.ReadFile(filepath.Join(e.dir, "state", "daemon.json"))
		return json.Unmarshal(b, &ds) == nil && ds.Avail == mb && ds.Emergency == emergency
	})
}

// spec-ramd-go §16.10 F, H with the real binary and daemon.
func TestHintHook(t *testing.T) {
	e := newEnv(t, "")
	if out := e.hint(hookIn("Bash", "ls")); out != "" {
		t.Fatalf("no daemon: %q", out)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "state")); err == nil {
		t.Fatal("hint created the state dir")
	}
	e.startDaemon()
	if out := e.hint(hookIn("Bash", "ls")); out != "" {
		t.Fatalf("normal: %q", out)
	}
	e.setAvail(3000)
	e.waitAvail(t, 3000, false)
	if out := e.hint(hookIn("Bash", "ls")); !strings.Contains(out, `"additionalContext":"ramroom: memory is tight (2.9 GB free)`) {
		t.Fatalf("tight: %q", out)
	}
	if out := e.hint(hookIn("Agent", "")); strings.Contains(out, "deny") || !strings.Contains(out, "memory is tight") {
		t.Fatalf("tight agent: %q", out)
	}
	e.setAvail(1000)
	e.waitAvail(t, 1000, true)
	if out := e.hint(hookIn("Agent", "")); !strings.Contains(out, `"permissionDecision":"deny"`) {
		t.Fatalf("danger agent: %q", out)
	}
	if out := e.hint(hookIn("Bash", "ls")); strings.Contains(out, "deny") || !strings.Contains(out, "about to run out") {
		t.Fatalf("danger bash must not block: %q", out)
	}
	if len(e.events("hint_deny")) == 0 || len(e.events("hint")) == 0 || len(e.events("hint_quiet")) == 0 {
		t.Fatal("hint decisions not logged")
	}
}

// §16.10 G: auto_queue on rewrites a learned big label; the rewritten line runs through the queue.
func TestHintAutoQueue(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("rewrite uses bash -c (Git Bash on Windows); covered on Linux and macOS")
	}
	e := newEnv(t, "auto_queue = \"on\"\n")
	e.startDaemon()
	os.WriteFile(filepath.Join(e.dir, "state", "learned.json"), []byte(`{"echo":{"peaks":[1500,1600],"secs":[1],"t":1}}`), 0o600)
	out := e.hint(hookIn("Bash", "echo hi-from-queue && echo second"))
	var o struct {
		H struct {
			Updated map[string]any `json:"updatedInput"`
			Context string         `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	json.Unmarshal([]byte(out), &o)
	cmd, _ := o.H.Updated["command"].(string)
	if !strings.HasPrefix(cmd, "ramroom run --label echo -- bash -c ") || !strings.Contains(o.H.Context, "1.6 GB") {
		t.Fatalf("rewrite: %q", out)
	}
	sh := exec.Command("sh", "-c", cmd)
	sh.Env = append(append([]string(nil), e.vars...), "PATH="+filepath.Dir(bin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	sh.Dir = e.dir
	res, err := sh.CombinedOutput()
	if err != nil || !strings.Contains(string(res), "hi-from-queue") || !strings.Contains(string(res), "second") {
		t.Fatalf("rewritten command: %v %s", err, res)
	}
	found := false
	for _, j := range e.history() {
		if j["label"] == "echo" {
			found = true
		}
	}
	if !found {
		t.Fatal("rewritten command did not go through ramroom run")
	}
	// nested (inside a ramroom job) stays as it is
	c := exec.Command(bin, "hint")
	c.Env = append(append([]string(nil), e.vars...), "RAMROOM_JOB_ID=j1")
	c.Stdin = strings.NewReader(hookIn("Bash", "echo x"))
	if b, _ := c.Output(); len(b) != 0 {
		t.Fatalf("nested rewritten: %s", b)
	}
}

// §16.6 setup question as a flag; Codex instructions printed, ~/.codex untouched.
func TestSetupAutoQueue(t *testing.T) {
	e := newEnv(t, "")
	cfg := filepath.Join(e.dir, "aq.toml")
	home := t.TempDir()
	out, code := e.run([]string{"RAMROOM_CONFIG=" + cfg, "HOME=" + home}, "setup", "--defaults", "--auto-queue=true")
	b, _ := os.ReadFile(cfg)
	if code != 0 || !strings.Contains(string(b), `auto_queue = "on"`) || !strings.Contains(out, "~/.codex/hooks.json") ||
		!strings.Contains(out, "hint --codex") {
		t.Fatalf("setup: %d %s\n%s", code, out, b)
	}
	if _, err := os.Stat(filepath.Join(home, ".codex")); err == nil {
		t.Fatal("setup touched ~/.codex")
	}
	out, _ = e.run([]string{"RAMROOM_CONFIG=" + filepath.Join(e.dir, "d.toml"), "HOME=" + home}, "setup", "--defaults")
	if b, _ := os.ReadFile(filepath.Join(e.dir, "d.toml")); strings.Contains(string(b), "auto_queue = \"on\"") {
		t.Fatalf("auto_queue must default off: %s", b)
	}
}
