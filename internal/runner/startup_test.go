package runner

import (
	"testing"
	"time"

	"github.com/mcpware/ramroom/internal/testkit"
)

func TestStartupBurst(t *testing.T) {
	for _, tc := range []struct {
		restart  bool
		need     float64
		expected int
	}{{false, 6144, 1}, {true, 6144, 1}, {false, 3072, 2}} {
		e := testkit.New(t)
		e.F.Mem.AvailMB = 10240
		sr := float64(10240)
		e.F.SliceRoom = &sr
		a := admitter(e)
		count := 0
		for _, id := range []string{"a", "b", "c"} {
			j := job(tc.need, true)
			j.NeedSource = "declared"
			j.ID = id
			j.Label = id
			j.Checkpoint = tc.restart
			j.Restart = tc.restart
			j.ClientPID = e.AddProc("ramroom", []string{"ramroom", "run"}, 5, 1)
			j.ClientStart = uint64(j.ClientPID)
			why := a.Decide(j, 3, 1, nil, j)
			t.Logf("restart=%t, need=%.0f, %s, admitted=%t, buffer=%.0f, reason=%s", tc.restart, tc.need, id, why == "", e.S.BufferMB(e.S.RunningJobs()), why)
			if why != "" {
				break
			}
			if err := a.Admitted(j); err != nil {
				t.Fatal(err)
			}
			count++
			if len(e.S.RunningJobs()) != count {
				t.Fatal("registry mismatch")
			}
		}
		if count != tc.expected {
			t.Fatal("observed", count)
		}
	}
}

func TestRecoverySpacing(t *testing.T) {
	e := testkit.New(t)
	a := admitter(e)
	e.F.Mem.AvailMB = 16000
	a.NotePressure()
	j := job(1024, true)
	if a.TryAdmit(j) == "" || a.TryAdmit(job(100, true)) != "" {
		t.Fatal("only fast lane during cooldown")
	}
	e.Now = e.Now.Add(3 * time.Second)
	if why := a.TryAdmit(j); why != "" {
		t.Fatal(why)
	}
	if err := a.Admitted(j); err != nil {
		t.Fatal(err)
	}
	if a.TryAdmit(job(1024, true)) == "" {
		t.Fatal("two starts together")
	}
	e.Now = e.Now.Add(3 * time.Second)
	if why := a.TryAdmit(job(1024, true)); why != "" {
		t.Fatal(why)
	}
}
