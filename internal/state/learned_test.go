package state

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/mcpware/ramroom/internal/config"
)

func testStore(t *testing.T) *Store {
	c := &config.Config{StateDir: t.TempDir(), HistoryN: 20, LearnedMaxLabels: 500, LearnedMaxVariants: 50, PeakPctl: 90}
	return New(c, nil)
}

// oldPeaks/oldLongest are the pre-§13.3 rules (scan every history line).
func oldPeaks(h []HistoryRec, label string, n int) []float64 {
	var p []float64
	for _, r := range h {
		if r.Label == label && r.PeakMB > 0 {
			p = append(p, r.PeakMB)
		}
	}
	return lastN(p, n)
}

func oldLongest(h []HistoryRec, label string, n int) float64 {
	var s []float64
	for _, r := range h {
		if r.Label == label {
			s = append(s, r.Secs)
		}
	}
	m := 0.0
	for _, x := range lastN(s, n) {
		m = math.Max(m, x)
	}
	return m
}

func writeHistory(t *testing.T, s *Store, h []HistoryRec) {
	f, err := os.Create(s.C.HistoryFile())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range h {
		b, _ := json.Marshal(r)
		f.Write(append(b, '\n'))
	}
	f.Close()
}

func TestMigrationMatchesOldRules(t *testing.T) {
	s := testStore(t)
	var h []HistoryRec
	for i := 0; i < 70; i++ {
		lab := []string{"a", "b", "c"}[i%3]
		peak := float64(i * 37 % 900)
		if i%7 == 0 {
			peak = 0 // runs with no peak count for time but not for memory
		}
		h = append(h, HistoryRec{T: float64(i), Label: lab, PeakMB: peak, Secs: float64(i * 13 % 400)})
	}
	writeHistory(t, s, h)
	for _, lab := range []string{"a", "b", "c", "never"} {
		if got, want := s.LabelPeaks(lab), oldPeaks(h, lab, 20); !equal(got, want) {
			t.Fatalf("%s peaks: got %v want %v", lab, got, want)
		}
		if got, want := s.LabelLongestSecs(lab), oldLongest(h, lab, 20); got != want {
			t.Fatalf("%s longest: got %v want %v", lab, got, want)
		}
	}
	// after a new run the table is written and the old file is left alone
	before, _ := os.ReadFile(s.C.HistoryFile())
	if err := s.RecordRun(HistoryRec{T: 100, Label: "a", PeakMB: 5000, Secs: 9000}); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(s.C.HistoryFile())
	if string(before) != string(after) {
		t.Fatal("history.jsonl was modified")
	}
	h = append(h, HistoryRec{T: 100, Label: "a", PeakMB: 5000, Secs: 9000})
	if got, want := s.LabelPeaks("a"), oldPeaks(h, "a", 20); !equal(got, want) {
		t.Fatalf("after run: got %v want %v", got, want)
	}
}

func TestLearnedStaysSmall(t *testing.T) {
	s := testStore(t)
	s.C.LearnedMaxLabels = 50
	for i := 0; i < 1000; i++ {
		s.RecordRun(HistoryRec{T: float64(i), Label: "job" + string(rune('A'+i%80)), PeakMB: 100, Secs: 1})
	}
	l := Learned{}
	ReadJSON(s.C.LearnedFile(), &l)
	if len(l) != 50 {
		t.Fatalf("want 50 labels, got %d", len(l))
	}
	for k, v := range l {
		if len(v.Peaks) > 20 || len(v.Secs) > 20 {
			t.Fatalf("%s keeps %d peaks %d secs", k, len(v.Peaks), len(v.Secs))
		}
	}
	m, _ := filepath.Glob(filepath.Join(s.C.StateDir, "*.tmp*"))
	if len(m) != 0 {
		t.Fatalf("leftover tmp files %v", m)
	}
}

// RAMROOM_REAL_HISTORY=<path to a real history.jsonl>: the table built from it
// gives the same answers as the old scan for every label (spec-ramd-go §13.7).
func TestRealHistory(t *testing.T) {
	p := os.Getenv("RAMROOM_REAL_HISTORY")
	if p == "" {
		t.Skip("set RAMROOM_REAL_HISTORY")
	}
	s := testStore(t)
	s.C.LearnedMaxLabels = 1 << 30
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(s.C.HistoryFile(), b, 0o600)
	h := s.History()
	by := map[string][]HistoryRec{}
	for _, r := range h {
		by[r.Label] = append(by[r.Label], r)
	}
	l := s.loadLearned()
	for lab, rs := range by {
		st := l[lab]
		if st == nil {
			t.Fatalf("%s missing", lab)
		}
		if want := oldPeaks(rs, lab, 20); !equal(st.Peaks, want) && !(len(st.Peaks) == 0 && len(want) == 0) {
			t.Fatalf("%s peaks: got %v want %v", lab, st.Peaks, want)
		}
		longest := 0.0
		for _, x := range st.Secs {
			longest = math.Max(longest, x)
		}
		if want := oldLongest(rs, lab, 20); longest != want {
			t.Fatalf("%s longest: got %v want %v", lab, longest, want)
		}
	}
	fi, _ := os.Stat(s.C.LearnedFile())
	t.Logf("%d runs, %d labels: all match; learned.json %d bytes", len(h), len(by), fi.Size())
}

func equal(a, b []float64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// §16.12: each label keeps a variant layer keyed by the whole command.
func TestLearnedVariants(t *testing.T) {
	s := testStore(t)
	for i := 0; i < 3; i++ {
		s.RecordRun(HistoryRec{T: float64(i), Label: "alloc.py", Variant: "python3 alloc.py 900", PeakMB: 900, Secs: 5})
	}
	if v, ok := s.VariantNeedMB("alloc.py", "python3 alloc.py 900"); !ok || v != 900 {
		t.Fatalf("variant p90: %v %v", v, ok)
	}
	if _, ok := s.VariantNeedMB("alloc.py", "python3 alloc.py 1300"); ok {
		t.Fatal("a variant never run has no record")
	}
	if m, ok := s.LabelMaxMB("alloc.py"); !ok || m != 900 {
		t.Fatalf("label max: %v %v", m, ok)
	}
	s.RecordRun(HistoryRec{T: 3, Label: "alloc.py", Variant: "python3 alloc.py 1300", PeakMB: 1300, Secs: 7})
	if v, ok := s.VariantNeedMB("alloc.py", "python3 alloc.py 1300"); !ok || v != 1300 {
		t.Fatalf("new variant: %v %v", v, ok)
	}
	if v, _ := s.VariantNeedMB("alloc.py", "python3 alloc.py 900"); v != 900 {
		t.Fatalf("old variant unchanged: %v", v)
	}
	if m, _ := s.LabelMaxMB("alloc.py"); m != 1300 {
		t.Fatalf("label max after: %v", m)
	}
	if _, ok := s.LabelMaxMB("never"); ok {
		t.Fatal("never-seen label has no max")
	}
	if _, ok := s.VariantNeedMB("alloc.py", ""); ok {
		t.Fatal("empty variant has no record")
	}
}

// §16.12: the label maximum is over every record the label keeps, variants included.
func TestLabelMaxIncludesVariants(t *testing.T) {
	s := testStore(t)
	s.RecordRun(HistoryRec{T: 1, Label: "x", Variant: "x big", PeakMB: 5000})
	for i := 0; i < 20; i++ { // pushes 5000 out of the label's last 20 peaks
		s.RecordRun(HistoryRec{T: float64(2 + i), Label: "x", Variant: "x small", PeakMB: 100})
	}
	if p := s.LabelPeaks("x"); len(p) != 20 || p[0] != 100 {
		t.Fatalf("label peaks %v", p)
	}
	if m, _ := s.LabelMaxMB("x"); m != 5000 {
		t.Fatalf("label max must still see the big variant: %v", m)
	}
}

// §16.12: at most LearnedMaxVariants per label (the one unused longest goes),
// 20 peaks and run times each.
func TestLearnedVariantsCapped(t *testing.T) {
	s := testStore(t)
	for i := 0; i < 120; i++ {
		s.RecordRun(HistoryRec{T: float64(i), Label: "x", Variant: "x " + string(rune('A'+i%60)), PeakMB: float64(100 + i), Secs: 1})
	}
	l := Learned{}
	ReadJSON(s.C.LearnedFile(), &l)
	vs := l["x"].Variants
	if len(vs) != 50 {
		t.Fatalf("want 50 variants, got %d", len(vs))
	}
	for k, v := range vs {
		if len(v.Peaks) > 20 || len(v.Secs) > 20 {
			t.Fatalf("%s keeps %d peaks %d secs", k, len(v.Peaks), len(v.Secs))
		}
	}
	// the 10 used longest ago (i%60 = 0..9 last at i=60..69) are gone
	if _, ok := vs["x A"]; ok {
		t.Fatal("least recently used variant kept")
	}
	if _, ok := vs["x "+string(rune('A'+59))]; !ok {
		t.Fatal("recent variant dropped")
	}
	for i := 0; i < 30; i++ {
		s.RecordRun(HistoryRec{T: float64(200 + i), Label: "x", Variant: "x Z", PeakMB: 1, Secs: 2})
	}
	ReadJSON(s.C.LearnedFile(), &l)
	if v := l["x"].Variants["x Z"]; len(v.Peaks) != 20 || len(v.Secs) != 20 {
		t.Fatalf("variant keeps 20: %+v", v)
	}
}

// §16.12: a learned.json written before variants existed still loads; the
// label layer is used and new runs start writing variants.
func TestOldLearnedWithoutVariants(t *testing.T) {
	s := testStore(t)
	os.MkdirAll(s.C.StateDir, 0o755)
	old := `{"alloc.py":{"peaks":[850,867,900],"secs":[5,5,5],"t":10,"last_peak":900,"last_lower":false}}`
	if err := os.WriteFile(s.C.LearnedFile(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if p := s.LabelPeaks("alloc.py"); len(p) != 3 {
		t.Fatalf("old peaks: %v", p)
	}
	if m, ok := s.LabelMaxMB("alloc.py"); !ok || m != 900 {
		t.Fatalf("old label max: %v %v", m, ok)
	}
	if _, ok := s.VariantNeedMB("alloc.py", "python3 alloc.py 900"); ok {
		t.Fatal("old table has no variants")
	}
	s.RecordRun(HistoryRec{T: 11, Label: "alloc.py", Variant: "python3 alloc.py 900", PeakMB: 910})
	if v, ok := s.VariantNeedMB("alloc.py", "python3 alloc.py 900"); !ok || v != 910 {
		t.Fatalf("variant written after upgrade: %v %v", v, ok)
	}
	if p := s.LabelPeaks("alloc.py"); len(p) != 4 {
		t.Fatalf("label layer kept: %v", p)
	}
}
