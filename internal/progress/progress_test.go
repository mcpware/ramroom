package progress

import (
	"math"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	cases := []struct {
		line string
		frac float64
		eta  float64
		src  string
		ok   bool
	}{
		{" 37%|███▋      | 37/100 [00:12<00:20,  3.08it/s]", 0.37, 20, "tqdm", true},
		{"train:  50%|█████     | 5/10 [1:00:00<1:02:03, 1.2s/it]", 0.5, 3723, "tqdm", true},
		{"Epoch 3/10", 0.3, 0, "count", true},
		{"[12/50] fetching", 0.24, 0, "count", true},
		{"step 120/500 loss=0.3", 0.24, 0, "count", true},
		{"downloaded 45% of file", 0.45, 0, "percent", true},
		{"45.5 %", 0.455, 0, "percent", true},
		{"loading config.yaml", 0, 0, "", false},
		{"ratio 3/2 is odd", 0, 0, "", false},      // n > total
		{"growth 250% this year", 0, 0, "", false}, // > 100 %
	}
	for _, c := range cases {
		r, ok := Parse(c.line)
		if ok != c.ok || (ok && (math.Abs(r.Fraction-c.frac) > 1e-9 || r.ETA != c.eta || r.Source != c.src)) {
			t.Errorf("%q: got %+v ok=%v, want %v %v %v %v", c.line, r, ok, c.frac, c.eta, c.src, c.ok)
		}
	}
}

func TestTrackerCarriageReturnAndCap(t *testing.T) {
	var tr Tracker
	tr.Write([]byte(" 10%|█ | 1/10 [00:01<00:09]\r 20%|██ | 2/10 [00:02<00:08]\r"))
	r, _, ok := tr.Last()
	if !ok || r.Fraction != 0.2 || r.ETA != 8 {
		t.Fatalf("got %+v", r)
	}
	tr.Write(make([]byte, 100000)) // a huge line without a newline
	if len(tr.line) > MaxLine {
		t.Fatalf("line kept %d bytes", len(tr.line))
	}
	tr.Write([]byte("\nEpoch 4/5\n"))
	if r, _, _ := tr.Last(); r.Fraction != 0.8 {
		t.Fatalf("got %+v", r)
	}
}

func TestRemaining(t *testing.T) {
	start := time.Unix(1000, 0)
	seen := start.Add(60 * time.Second)
	now := seen.Add(10 * time.Second)
	if left, ok := Remaining(Reading{Fraction: 0.25}, seen, start, now); !ok || left != 170 {
		t.Fatalf("25%% after 60 s, 10 s ago: %v", left) // 240 total − 60 − 10
	}
	if left, _ := Remaining(Reading{Fraction: 0.5, ETA: 100}, seen, start, now); left != 90 {
		t.Fatalf("job's own ETA: %v", left)
	}
	if _, ok := Remaining(Reading{}, seen, start, now); ok {
		t.Fatal("nothing to say")
	}
}
