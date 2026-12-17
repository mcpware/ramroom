//go:build linux && e2e

package e2e

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Hash names, types, permissions and file bytes, including empty directories.
func shadowDigest(t *testing.T, dir string) string {
	t.Helper()
	h := sha256.New()
	err := fs.WalkDir(os.DirFS(dir), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%q %o ", name, info.Mode())
		if !d.IsDir() {
			b, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "%x", sha256.Sum256(b))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func shadowFixture(t *testing.T) (*env, string) {
	t.Helper()
	e := newEnv(t, "")
	original, copyDir := t.TempDir(), t.TempDir()
	files := map[string]string{
		"running/dead.json":   `{"id":"dead","client_pid":0}`,
		"queue/0-broken.json": "{",
		"queue/1-dead.json":   `{"id":"dead","client_pid":0}`,
		"queue/2-live.json":   fmt.Sprintf(`{"id":"waiting","queued_at":1,"need_mb":1400,"client_pid":%d}`, os.Getpid()),
		"running/live.json":   fmt.Sprintf(`{"id":"live","client_pid":%d,"need_mb":100,"unit":"python.scope"}`, os.Getpid()),
		"usage/live.json":     `{"t":1,"since":1,"samples":[[1,100]]}`,
		"status.json":         `{"jobs":[{"id":"live","mb":100}],"sessions":[{"pid":4321,"name":"snapshot","mb":1024,"status":"idle","talk_age_min":120,"status_age_min":120,"reapable":true,"why_not":null}]}`,
		"results/old.json":    "{}", "stopped/old.json": "{}", "ctl/old.json": "{}", "joblogs/old.log": "log",
		"stale.tmp": "tmp", "history.jsonl": `{"label":"old","peak_mb":123}`, "events.jsonl": "{}", "killed_sessions.jsonl": "{}",
	}
	for name, body := range files {
		p := filepath.Join(original, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.CopyFS(copyDir, os.DirFS(original)); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-30 * 24 * time.Hour)
	for name := range files {
		if err := os.Chtimes(filepath.Join(copyDir, name), old, old); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		if err := exec.Command("chmod", "-R", "u+w", copyDir).Run(); err != nil {
			t.Error(err)
		}
	})
	if err := exec.Command("chmod", "-R", "a-w", copyDir).Run(); err != nil {
		t.Fatal(err)
	}
	// One 1,400 MB ticket plus a 4,096 MB floor leaves a 496 MB
	// shortfall. Only the session in Python's snapshot can cover it.
	e.setAvail(5000)
	cfg := filepath.Join(e.dir, "config.toml")
	if err := os.WriteFile(cfg, []byte("slice='ramroomtest.slice'\nfloor_mb=4096\nhard_mb=2048\nreap_idle_claude_sessions=true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return e, copyDir
}

// Run the full §17.6 interval with RAMROOM_SHADOW_SOAK=1 and go test -timeout=12m.
func TestShadowReadOnlyAcceptance(t *testing.T) {
	e, dir := shadowFixture(t)
	before := shadowDigest(t, dir)
	cmd := e.cmd(nil, "daemon", "--shadow", "--read-state", dir)
	var output bytes.Buffer
	cmd.Stderr = &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	duration := 3 * time.Second
	if os.Getenv("RAMROOM_SHADOW_SOAK") == "1" {
		duration = 10 * time.Minute
	}
	select {
	case err := <-done:
		t.Fatalf("shadow exited early: %v: %s", err, &output)
	case <-time.After(duration):
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil || output.Len() > 0 {
			t.Fatalf("shadow: %v: %s", err, &output)
		}
	case <-time.After(15 * time.Second):
		cmd.Process.Kill()
		<-done
		t.Fatal("shadow did not stop")
	}
	after := shadowDigest(t, dir)
	if before != after {
		t.Fatalf("input changed: %s -> %s", before, after)
	}
	log, err := os.ReadFile(filepath.Join(e.dir, "state", "ramroom-shadow.log"))
	if err != nil {
		t.Fatal(err)
	}
	// §18.3 (2026-12-04): the starving queue in the foreign snapshot is judged
	// (a queue_starved decision) but never reaps the idle session.
	count := 0
	for _, line := range bytes.Split(bytes.TrimSpace(log), []byte{'\n'}) {
		var event map[string]any
		if err := json.Unmarshal(line, &event); err != nil || event["event"] == "error" {
			t.Fatalf("shadow log error: %s", line)
		}
		if event["event"] == "kill" && event["target"] == "session-4321" {
			t.Fatalf("starving queue reaped the session: %s", line)
		}
		if event["event"] == "queue_starved" && event["job"] == "waiting" && event["shadow"] == true {
			count++
		}
	}
	if count == 0 {
		t.Fatal("no queue decision for the foreign snapshot")
	}
	t.Logf("duration=%s sha256_before=%s sha256_after=%s queue_decisions=%d", duration, before, after, count)
}

// chmod and hashing alone miss unsuccessful unlink attempts: those errors
// were ignored by the legacy ticket and running-job readers.
func TestShadowNoWriteSyscalls(t *testing.T) {
	trace, err := exec.LookPath("strace")
	if err != nil {
		t.Skip("syscall audit requires strace")
	}
	e, dir := shadowFixture(t)
	// Force the normal append/rename rotation path on the very first event.
	log := filepath.Join(e.dir, "state", "ramroom-shadow.log")
	if err := os.Mkdir(filepath.Dir(log), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(log, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(log, 6<<20); err != nil {
		t.Fatal(err)
	}
	traceFile := filepath.Join(e.dir, "syscalls")
	cmd := e.cmd(nil, "daemon", "--shadow", "--read-state", dir, "--once")
	cmd.Args = append([]string{trace, "-ff", "-qq", "-yy", "-s", "4096", "-o", traceFile, "-e", "trace=%file,%desc"}, cmd.Args...)
	cmd.Path = trace
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("strace: %v: %s", err, out)
	}
	if _, err := os.Stat(log + ".1"); err != nil {
		t.Fatalf("shadow log did not rotate: %v", err)
	}
	traces, err := filepath.Glob(traceFile + ".*") // one file per thread keeps syscall arguments together
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	for _, path := range traces {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(b), "\n") {
			if !strings.Contains(line, dir) {
				continue
			}
			op, _, _ := strings.Cut(line, "(")
			switch op {
			case "open", "openat", "openat2":
				if strings.Contains(line, "O_WRONLY") || strings.Contains(line, "O_RDWR") || strings.Contains(line, "O_CREAT") || strings.Contains(line, "O_TRUNC") {
					t.Fatal(line)
				}
				reads++
			case "execve", "execveat": // the input directory is a command-line argument
			case "newfstatat", "stat", "lstat", "fstat", "statx", "statfs", "fstatfs",
				"readlink", "readlinkat", "access", "faccessat", "faccessat2",
				"getdents", "getdents64", "read", "pread64", "close", "lseek", "epoll_ctl":
			case "fcntl":
				if !strings.Contains(line, "F_GET") && !strings.Contains(line, "F_SETFL") {
					t.Fatal(line)
				}
			default:
				t.Fatalf("unexpected syscall targeting shadow input: %s", line)
			}
		}
	}
	if reads == 0 {
		t.Fatal("trace did not capture reads of the observed directory")
	}
}
