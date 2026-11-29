package state

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCleanStale(t *testing.T) {
	s := testStore(t)
	s.C.StaleTmp, s.C.JobLogKeep, s.C.KilledKeep = time.Hour, 7*24*time.Hour, 3
	s.C.EnsureDirs()
	old := time.Now().Add(-2 * time.Hour)
	week := time.Now().Add(-8 * 24 * time.Hour)
	mk := func(p string, mt time.Time) string {
		os.WriteFile(p, nil, 0o600)
		os.Chtimes(p, mt, mt)
		return p
	}
	oldTmp := mk(filepath.Join(s.C.QueueDir(), "x.json.tmp"), old)
	newTmp := mk(filepath.Join(s.C.ResultDir(), "y.json.tmp123"), time.Now())
	oldLog := mk(filepath.Join(s.C.JobLogDir(), "a.log"), week)
	newLog := mk(filepath.Join(s.C.JobLogDir(), "b.log"), time.Now())
	keep := mk(filepath.Join(s.C.RunningDir(), "r.json"), old)
	var kl []string
	for i := 0; i < 10; i++ {
		kl = append(kl, fmt.Sprintf(`{"n":%d}`, i))
	}
	os.WriteFile(s.C.KilledFile(), []byte(strings.Join(kl, "\n")+"\n"), 0o600)

	if n := s.CleanStale(); n != 2 {
		t.Fatalf("removed %d files, want 2", n)
	}
	for p, want := range map[string]bool{oldTmp: false, newTmp: true, oldLog: false, newLog: true, keep: true} {
		_, err := os.Stat(p)
		if (err == nil) != want {
			t.Fatalf("%s exists=%v, want %v", p, err == nil, want)
		}
	}
	b, _ := os.ReadFile(s.C.KilledFile())
	if string(b) != "{\"n\":7}\n{\"n\":8}\n{\"n\":9}\n" {
		t.Fatalf("killed file kept %q", b)
	}
}
