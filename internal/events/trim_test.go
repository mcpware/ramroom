package events

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTrimOnlyWhenAllCaughtUp(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "events.jsonl")
	for i := 0; i < 50; i++ {
		Append(file, Event{Session: "s1", Kind: "finished", Text: strings.Repeat("x", 100)})
	}
	fi, _ := os.Stat(file)
	writeOffset(offsetPath(dir, "s1"), fi.Size()/2)
	if Trim(dir, file, 1000, 24*time.Hour, time.Now()) {
		t.Fatal("trimmed while s1 had unread events")
	}
	writeOffset(offsetPath(dir, "s1"), fi.Size())
	if !Trim(dir, file, 1000, 24*time.Hour, time.Now()) {
		t.Fatal("did not trim when everyone had read everything")
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("file still there")
	}
	// the next event reaches s1's watcher
	Append(file, Event{Session: "s1", Kind: "finished", Text: "after trim"})
	got := Pending(dir, file, "s1")
	if len(got) != 1 || got[0].Text != "after trim" {
		t.Fatalf("after trim s1 sees %v", got)
	}
}

func TestTrimIgnoresGoneSession(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "events.jsonl")
	for i := 0; i < 50; i++ {
		Append(file, Event{Session: "gone", Text: strings.Repeat("x", 100)})
	}
	op := offsetPath(dir, "gone")
	writeOffset(op, 0)
	old := time.Now().Add(-48 * time.Hour)
	os.Chtimes(op, old, old)
	if !Trim(dir, file, 1000, 24*time.Hour, time.Now()) {
		t.Fatal("a session gone for 2 days blocked trimming")
	}
}

func TestWatcherAfterTrim(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "events.jsonl")
	for i := 0; i < 20; i++ {
		Append(file, Event{Session: "s", Text: strings.Repeat("y", 100)})
	}
	var buf bytes.Buffer
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() { Watch(dir, file, "s", &buf, 20*time.Millisecond, stop); close(done) }()
	time.Sleep(100 * time.Millisecond) // watcher starts at the end
	if !Trim(dir, file, 1000, 24*time.Hour, time.Now()) {
		t.Fatal("no trim")
	}
	Append(file, Event{Session: "s", Text: "new one"})
	time.Sleep(150 * time.Millisecond)
	close(stop)
	<-done
	if !strings.Contains(buf.String(), "new one") {
		t.Fatalf("watcher missed the event after trim: %q", buf.String())
	}
}
