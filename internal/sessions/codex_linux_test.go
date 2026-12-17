package sessions

import (
	"fmt"
	"github.com/mcpware/ramroom/internal/config"
	"github.com/mcpware/ramroom/internal/plat"
	"golang.org/x/sys/unix"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestIdleCodexChecks(t *testing.T) {
	dir := t.TempDir()
	cfg := config.ForTest(dir)
	cfg.Resume = true
	cfg.CodexSessionsDir = dir
	id := "00000000-0000-0000-0000-000000000001"
	path := filepath.Join(dir, "rollout-test-"+id+".jsonl")
	if err := os.WriteFile(path, []byte(`{"type":"event_msg","payload":{"type":"task_complete"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-3 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	fd, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer fd.Close()
	// A dedicated child holds a real PTY and transcript. All signals go to a fake platform.
	tty, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skip("no PTY")
	}
	defer tty.Close()
	cmd := exec.Command("/bin/sleep", "8")
	if err := unix.IoctlSetPointerInt(int(tty.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(int(tty.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer slave.Close()
	cmd.Stdin = slave
	cmd.ExtraFiles = []*os.File{fd}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Signal(os.Interrupt); cmd.Wait() }()
	pid := cmd.Process.Pid
	name, err := os.Readlink(fmt.Sprintf("/proc/%d/fd/0", pid))
	if err != nil || name != slave.Name() {
		t.Fatal("PTY not found", name, err)
	}
	p := plat.Proc{Name: "codex", Args: []string{"codex"}, PID: pid, Start: 1}
	f := &plat.Fake{Proc: []plat.Proc{p}}
	tr := NewTracker(cfg, f)
	t.Setenv("PATH", dir)
	pane := func(attached int) {
		if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = capture-pane ]; then echo '›'; echo '? for shortcuts'; exit; fi\necho '%s %d %d %%1 3 detached'\n", name, attached, old.Unix())), 0700); err != nil {
			t.Fatal(err)
		}
	}
	pane(0)
	if len(tr.Codex(f.Proc)) != 0 {
		t.Fatal("opt in required")
	}
	cfg.ReapIdleCodex = true
	ss := tr.Codex(f.Proc)
	if len(ss) != 1 || ss[0].SessionID != id {
		t.Fatalf("no eligible session: %v", ss)
	}
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = capture-pane ]; then echo '› unsent'; exit; fi\necho '%s 0 %d %%1 3 detached'\n", name, old.Unix())), 0700); err != nil {
		t.Fatal(err)
	}
	if tr.CloseCodex(ss[0]) == nil || len(f.Actions) != 0 {
		t.Fatal("draft appeared before close")
	}
	pane(1)
	if tr.CloseCodex(ss[0]) == nil || len(f.Actions) != 0 {
		t.Fatal("reattached session")
	}
	pane(0)
	if len(tr.Codex([]plat.Proc{p, {PPID: pid}})) != 0 {
		t.Fatal("child still running")
	}
	if err := tr.CloseCodex(ss[0]); err != nil {
		t.Fatal(err)
	}
	if len(tr.KilledSessions(false)) != 1 || !f.Did(fmt.Sprintf("stopproc %d force=false", pid)) {
		t.Fatal(f.Actions)
	}
}
