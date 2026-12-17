package daemon

import (
	"testing"
	"time"

	"github.com/mcpware/ramroom/internal/plat"
	"github.com/mcpware/ramroom/internal/queue"
	"github.com/mcpware/ramroom/internal/state"
	"github.com/mcpware/ramroom/internal/testkit"
)

type profilePlatform struct {
	*plat.Fake
	stat plat.MemoryStat
}

func (*profilePlatform) Name() string { return "linux-systemd" }
func (p *profilePlatform) JobMemoryStat(unit string) (string, *plat.MemoryStat) {
	if unit == "upload.scope" {
		return "agents.slice", &p.stat
	}
	return "other.slice", &p.stat
}

func (*profilePlatform) SliceMemoryStat(string) (*float64, *plat.MemoryStat) {
	cur := 500.0
	return &cur, &plat.MemoryStat{AnonMB: 100, FileMB: 350, InactiveFileMB: 320, ShmemMB: 2}
}

func TestMemoryProfileAndMinuteBreakdown(t *testing.T) {
	e := testkit.New(t)
	read := testkit.CaptureLog(t)
	d := newD(e)
	p := &profilePlatform{Fake: e.F}
	d.P, d.Shadow = p, true
	e.C.Slice = "agents.slice"
	j := e.Running("upload", 200, 100, 120, time.Minute, func(j *state.Job) {
		j.Handle = plat.Handle{Mode: "systemd", Unit: "upload.scope"}
	})
	e.Running("other", 10, 10, 10, time.Minute, func(j *state.Job) {
		j.Handle = plat.Handle{Mode: "systemd", Unit: "other.scope"}
	})
	p.stat = plat.MemoryStat{AnonMB: 50, InactiveFileMB: 45}
	d.Tick()
	e.Now = e.Now.Add(time.Second)
	e.F.Jobs[plat.Key(j.Handle)].Alive = false
	d.Tick() // one unreadable sample while the supervisor is still registered
	e.Now = e.Now.Add(58 * time.Second)
	e.F.Jobs[plat.Key(j.Handle)].Alive = true
	e.SetUsage(j, 90, 155)
	p.stat = plat.MemoryStat{AnonMB: 30, InactiveFileMB: 10}
	d.Tick()
	if got := read("job_mem_profile"); len(got) != 0 {
		t.Fatalf("early profiles: %v", got)
	}
	e.S.UnregisterRunning(j.ID)
	e.Now = e.Now.Add(time.Second)
	d.Tick()
	d.Tick()
	profiles := read("job_mem_profile")
	if len(profiles) != 1 {
		t.Fatalf("profiles: %v", profiles)
	}
	f := profiles[0]
	if f["job"] != j.ID || f["label"] != j.Label || f["peak_cg_mb"] != 155.0 || f["peak_anon_mb"] != 50.0 || f["peak_ws_mb"] != 80.0 {
		t.Fatalf("profile: %v", f)
	}
	b := read("mem_breakdown")
	if len(b) != 2 || b[0]["jobs_current_mb"] != 100.0 || b[1]["jobs_current_mb"] != 0.0 {
		t.Fatalf("breakdowns: %v", b)
	}
	for _, row := range b {
		if row["available_mb"] != p.Mem.AvailMB || row["slice_current_mb"] != 500.0 || row["slice_anon_mb"] != 100.0 || row["slice_file_mb"] != 350.0 || row["slice_inactive_file_mb"] != 320.0 || row["slice_shmem_mb"] != 2.0 || row["shadow"] != true {
			t.Fatalf("breakdown: %v", row)
		}
	}
}

type workingSetFake struct {
	*plat.Fake
	measurement plat.Usage
}

func (p *workingSetFake) Usage(_ plat.Handle) plat.Usage { return p.measurement }

func TestSampledWorkingSetPeak(t *testing.T) {
	e := testkit.New(t)
	d := newD(e)
	d.UseMemoryUsage()
	j := e.Running("sampled", 3000, 0, 0, time.Hour, nil)
	p := &workingSetFake{Fake: e.F}
	d.S.P = p
	for _, mb := range []float64{100, 2048, 500} {
		p.measurement = plat.Usage{CurMB: mb, RawPeakMB: 5120, WorkingSet: true, OK: true}
		d.usage.sample(d, []*state.Job{j}, d.nowF())
		e.Now = e.Now.Add(time.Second)
	}
	if got := d.S.RecentPeakMB(j); got != 2048 {
		t.Fatal(got)
	}
	p.measurement = plat.Usage{}
	d.usage.sample(d, []*state.Job{j}, d.nowF())
	if reply := d.control(queue.Msg{Op: "working_set_peak", ID: j.ID}); !reply.OK || reply.Data != 2048.0 {
		t.Fatal(reply)
	}
}
