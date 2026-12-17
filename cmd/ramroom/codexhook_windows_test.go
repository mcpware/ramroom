package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// The Codex hook line must run under cmd.exe the way Codex starts it:
// %COMSPEC% /C "<command line>" passed raw (openai/codex
// codex-rs/hooks/src/engine/command_runner.rs build_command), from a folder
// with a space in its name.
func TestCodexHookRunsUnderCmd(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "My Tools (x86)")
	os.MkdirAll(dir, 0o755)
	exe := filepath.Join(dir, "ramroom.cmd")
	os.WriteFile(exe, []byte("@echo got %*\r\n"), 0o644)
	line := codexHookQuote(exe) + " hint --codex"
	comspec := os.Getenv("COMSPEC")
	if comspec == "" {
		comspec = "cmd.exe"
	}
	c := exec.Command(comspec)
	c.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /C "` + line + `"`}
	out, err := c.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "got hint --codex") {
		t.Fatalf("%s -> %v: %s", line, err, out)
	}
}
