package state_test

import (
	"testing"
	"time"

	"github.com/mcpware/ramroom/internal/state"
	"github.com/mcpware/ramroom/internal/testkit"
)

// spec-ramd-go §16.13 item 3: flat or rising over the last 3 minutes, and
// reservation − 10-minute peak.
func TestTrendAndOverReserved(t *testing.T) {
	e := testkit.New(t)
	j := e.Running("j", 3072, 1000, 1000, time.Minute, nil)
	if got := e.S.Trend(j); got != "rising" {
		t.Fatalf("no record yet counts as rising (just started): %s", got)
	}
	now := float64(e.Now.UnixNano()) / 1e9
	rec := &state.UsageRecord{T: now, Since: now - 300, Lifetime: 1000}
	for s := 300.0; s >= 0; s -= 10 {
		rec.Samples = append(rec.Samples, [2]float64{now - s, 1000})
	}
	e.S.Usage = func(string) (*state.UsageRecord, bool) { return rec, true }
	if got := e.S.Trend(j); got != "flat" {
		t.Fatalf("flat: %s", got)
	}
	if got := e.S.OverReservedMB(j); got != 3072-1000 {
		t.Fatalf("over %v", got)
	}
	rec.Samples[len(rec.Samples)-10][1] = 880 // 90 s ago it used 120 MB less
	if got := e.S.Trend(j); got != "rising" {
		t.Fatalf("rising: %s", got)
	}
	rec.Samples[len(rec.Samples)-10][1] = 1000
	rec.Samples[0][1] = 500 // older than 3 minutes: does not count
	if got := e.S.Trend(j); got != "flat" {
		t.Fatalf("outside the window: %s", got)
	}
	e.SetUsage(j, 3500, 3500)
	if got := e.S.OverReservedMB(j); got >= 0 {
		t.Fatalf("using more than reserved is negative: %v", got)
	}
}

func TestStableOverestimate(t *testing.T) {
	e := testkit.New(t)
	j := e.Running("stable", 8192, 2048, 2048, 3*time.Minute, nil)
	jobs := []*state.Job{j}
	now := float64(e.Now.UnixNano()) / 1e9
	rec := &state.UsageRecord{T: now, Since: now - 120, Lifetime: 2048}
	e.S.Usage = func(string) (*state.UsageRecord, bool) { return rec, true }
	check := func(want float64) {
		t.Helper()
		if got := e.S.BufferMB(jobs); got != want {
			t.Fatalf("buffer %.0f, want %.0f", got, want)
		}
	}
	for sec := 0; sec <= 120; sec += 10 {
		rec.Samples = append([][2]float64{{now - float64(sec), 2048}}, rec.Samples...)
		switch sec {
		case 60:
			check(6144)
		case 90:
			check(3584)
		case 120:
			check(1024)
		}
	}
	if e.S.ReservedMB(j) != 8192 {
		t.Fatal("emergency reference changed")
	}
	e.SetUsage(j, 3072, 3072)
	check(5120)
	e.SetUsage(j, 2048, 3072)
	check(2560)
	e.Now = e.Now.Add(20 * time.Second)
	check(6144)
	e.Now = e.Now.Add(-20 * time.Second)
	rec.Samples = append(rec.Samples[:6], rec.Samples[8:]...)
	check(6144)
}
