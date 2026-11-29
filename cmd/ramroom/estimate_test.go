package main

import "testing"

func TestExtrapolate(t *testing.T) {
	lin := extrapolate([][2]float64{{1, 110}, {3, 130}, {10, 200}}, 30, 1.5)
	if lin.Nonlinear || lin.PredMB < 395 || lin.PredMB > 405 {
		t.Fatalf("linear: %+v", lin)
	}
	sq := extrapolate([][2]float64{{2, 8}, {4, 32}, {8, 128}}, 16, 1.5)
	if !sq.Nonlinear {
		t.Fatalf("accelerating should be flagged: %+v", sq)
	}
	flat := extrapolate([][2]float64{{1, 100}, {2, 99}, {3, 99}}, 100, 1.5) // early slope ≤ 0, late slope 0: fixed overhead
	if flat.Nonlinear || flat.PredMB < 100 {
		t.Fatalf("flat: %+v", flat)
	}
}
