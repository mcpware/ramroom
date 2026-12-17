package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mcpware/ramroom/internal/config"
	"github.com/mcpware/ramroom/internal/msg"
)

// copyPlugin copies plugin/bin into a temp folder with VERSION set to version.
func copyPlugin(t *testing.T, version string) string {
	dir := t.TempDir()
	for _, f := range []string{"ramroom", "SHA256SUMS"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "plugin", "bin", f))
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir, f), b, 0o755)
	}
	os.WriteFile(filepath.Join(dir, "VERSION"), []byte(version+"\n"), 0o644)
	return dir
}

// Front-end QA S2: the plugin launcher keeps <cache>/ramroom/bin/ramroom
// pointing at the current version, moves it on a version change, and tells
// the binary the stable path (RAMROOM_STABLE_BIN). The binaries are already
// in place, so nothing is downloaded. $CLAUDE_PLUGIN_DATA points at an empty
// folder: the launcher must not use it (the AI's shell does not get it).
func TestS2LauncherStablePath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the sh launcher is tested on Linux and macOS")
	}
	cache := t.TempDir()
	data := filepath.Join(cache, "ramroom")
	bin := filepath.Join(data, "bin")
	os.MkdirAll(bin, 0o755)
	fake := func(version string) string {
		name := "ramroom-" + version + "-" + runtime.GOOS + "-" + runtime.GOARCH
		os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\necho \""+version+" $RAMROOM_STABLE_BIN\"\n"), 0o755)
		return name
	}
	run := func(plugin string) string {
		c := exec.Command("sh", filepath.Join(plugin, "ramroom"), "version")
		c.Env = append(os.Environ(), "XDG_CACHE_HOME="+cache, "CLAUDE_PLUGIN_DATA="+t.TempDir(), "RAMROOM_DEV_BIN=")
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	stable := filepath.Join(bin, "ramroom")
	v1 := fake("0.1.0")
	if out := run(copyPlugin(t, "0.1.0")); out != "0.1.0 "+stable {
		t.Fatalf("first run: %q", out)
	}
	if l, err := os.Readlink(stable); err != nil || l != v1 {
		t.Fatalf("stable link: %q %v", l, err)
	}
	if out, err := exec.Command(stable).CombinedOutput(); err != nil || !strings.HasPrefix(string(out), "0.1.0") {
		t.Fatalf("the stable path runs the current version: %s %v", out, err)
	}
	v2 := fake("0.2.0")
	if out := run(copyPlugin(t, "0.2.0")); out != "0.2.0 "+stable {
		t.Fatalf("after the update: %q", out)
	}
	if l, _ := os.Readlink(stable); l != v2 {
		t.Fatalf("the link follows the update: %q", l)
	}
	if _, err := os.Stat(filepath.Join(bin, v1)); err != nil {
		t.Fatal("the old version stays (a running daemon may use it)")
	}
	m, _ := filepath.Glob(filepath.Join(bin, "ramroom.*"))
	if len(m) != 0 {
		t.Fatalf("no temp files left: %v", m)
	}
}

// Front-end QA S2: setup prints the stable path in the Codex hook when the
// launcher gave one, else this executable.
func TestS2SetupPrintsStablePath(t *testing.T) {
	msg.SetLang("en")
	stable := filepath.Join(t.TempDir(), "ramroom")
	os.WriteFile(stable, nil, 0o755)
	capture := func() string {
		r, w, _ := os.Pipe()
		old := os.Stdout
		os.Stdout = w
		printHooks(&config.Config{Hint: true})
		w.Close()
		os.Stdout = old
		var b bytes.Buffer
		b.ReadFrom(r)
		return b.String()
	}
	// the hook is printed as JSON, so a Windows path shows up quoted and with \\
	inJSON := func(exe string) string {
		b, _ := json.Marshal(codexHookQuote(exe) + " hint --codex")
		return string(b)
	}
	t.Setenv("RAMROOM_STABLE_BIN", stable)
	if out := capture(); !strings.Contains(out, inJSON(stable)) {
		t.Fatalf("stable path: %s", out)
	}
	t.Setenv("RAMROOM_STABLE_BIN", filepath.Join(t.TempDir(), "missing"))
	if out := capture(); !strings.Contains(out, inJSON(self())) {
		t.Fatalf("no stable file: this executable: %s", out)
	}
}
