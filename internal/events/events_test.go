package events

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

// A watcher prints only its session's events; after a restart it resumes
// where it was, so a notice written while the session was closed arrives.
func TestWatchResumes(t *testing.T) {
	dir := t.TempDir()
	file := dir + "/events.jsonl"
	Append(file, Event{Session: "S1", Job: "old", Label: "x", Kind: "finished", Text: "before install"})
	var out bytes.Buffer
	stop := make(chan struct{})
	go func() {
		time.Sleep(150 * time.Millisecond)
		Append(file, Event{Session: "S1", Job: "j1", Label: "train", Kind: "finished", Text: "done"})
		Append(file, Event{Session: "S2", Job: "j2", Label: "other", Kind: "finished", Text: "not mine"})
		time.Sleep(150 * time.Millisecond)
		close(stop)
	}()
	Watch(dir, file, "S1", &out, 20*time.Millisecond, stop)
	s := out.String()
	if !strings.Contains(s, "j1") || strings.Contains(s, "j2") || strings.Contains(s, "before install") {
		t.Fatalf("first watch printed %q", s)
	}
	// session closed; a notice arrives; session comes back
	Append(file, Event{Session: "S1", Job: "j3", Label: "late", Kind: "oom_killed", Text: "while away"})
	if p := Pending(dir, file, "S1"); len(p) != 1 || p[0].Job != "j3" {
		t.Fatalf("pending %+v", p)
	}
	out.Reset()
	stop2 := make(chan struct{})
	go func() { time.Sleep(100 * time.Millisecond); close(stop2) }()
	Watch(dir, file, "S1", &out, 20*time.Millisecond, stop2)
	if s := out.String(); !strings.Contains(s, "j3") || strings.Contains(s, "j1") {
		t.Fatalf("second watch printed %q", s)
	}
}
