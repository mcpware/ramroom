package logx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRoutineSkippedUnlessFull(t *testing.T) {
	p := filepath.Join(t.TempDir(), "ramroom.log")
	SetFile(p)
	Configure(5, false)
	Event("queue_wait", F{"job": "a"})
	Event("kill", F{"job": "a"})
	b, _ := os.ReadFile(p)
	if strings.Contains(string(b), "queue_wait") || !strings.Contains(string(b), `"kill"`) {
		t.Fatalf("changes mode wrote %q", b)
	}
	Configure(5, true)
	Event("queue_wait", F{"job": "b"})
	b, _ = os.ReadFile(p)
	if !strings.Contains(string(b), "queue_wait") {
		t.Fatalf("full mode dropped routine: %q", b)
	}
}

func TestRotatesAtCapKeepingTwoFiles(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "ramroom.log")
	SetFile(p)
	Configure(1, false)
	pad := strings.Repeat("x", 2000)
	for i := 0; i < 2000; i++ { // ~4 MB written in total
		Event("error", F{"pad": pad})
	}
	for _, f := range []string{p, p + ".1"} {
		fi, err := os.Stat(f)
		if err != nil {
			t.Fatalf("missing %s: %v", f, err)
		}
		if fi.Size() > (1<<20)+4096 {
			t.Fatalf("%s is %d bytes, over the 1 MB cap", f, fi.Size())
		}
	}
	m, _ := filepath.Glob(filepath.Join(dir, "*"))
	if len(m) != 2 {
		t.Fatalf("want exactly 2 files, got %v", m)
	}
}

func TestReady(t *testing.T) {
	SetFile("")
	if Ready() {
		t.Fatal("no file: not ready")
	}
	SetFile(t.TempDir() + "/x.log")
	defer SetFile("")
	if !Ready() {
		t.Fatal("file set: ready")
	}
}
