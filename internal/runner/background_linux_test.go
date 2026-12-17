package runner

import (
	"testing"

	"github.com/mcpware/ramroom/internal/testkit"
)

func TestBackgroundFloor(t *testing.T) {
	e := testkit.New(t)
	a := admitter(e)
	e.F.Mem.AvailMB = 16000
	e.C.BackgroundDisk = 1e15
	j := job(2048, true)
	if a.Decide(j, 3, 1, nil, j) == "" {
		t.Fatal("background work started on low disk")
	}
	if why := a.Decide(j, 1, 1, nil, j); why != "" {
		t.Fatal(why)
	}
	if why := a.Decide(job(64, true), 3, 1, nil, nil); why != "" {
		t.Fatal(why)
	}
}

func TestCPUWait(t *testing.T) {
	data := []byte("some avg10=15.25 avg60=3.21 avg300=1.05 total=500")
	if cpuWait(data, nil, 15.25) == "" || cpuWait(data, nil, 16) != "" || cpuWait(nil, nil, 10) == "" {
		t.Fatal("CPU threshold or malformed reading")
	}
}
