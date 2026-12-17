package daemon

import (
	"math"
	"time"

	"github.com/mcpware/ramroom/internal/logx"
	"github.com/mcpware/ramroom/internal/plat"
	"github.com/mcpware/ramroom/internal/state"
)

type memoryLog struct {
	profiles  map[string]*jobMemoryProfile
	lastSlice time.Time
}

type jobMemoryProfile struct {
	label                    string
	peakCG, peakAnon, peakWS float64
	hasStat                  bool
}

func (m *memoryLog) sample(d *Daemon, jobs []*state.Job, observed map[string]plat.Usage, available float64) {
	reader, ok := d.P.(plat.CgroupMemoryReader)
	if !ok {
		return
	}
	if m.profiles == nil {
		m.profiles = make(map[string]*jobMemoryProfile)
	}
	live := make(map[string]bool, len(jobs))
	var jobsMB float64
	for _, j := range jobs {
		live[j.ID] = true
		us, ok := observed[j.ID]
		if !ok {
			continue
		}
		p := m.profiles[j.ID]
		if p == nil {
			p = &jobMemoryProfile{}
			m.profiles[j.ID] = p
		}
		if j.Label != "" {
			p.label = j.Label
		}
		raw, peak := us.CurMB, us.PeakMB
		if us.WorkingSet {
			raw, peak = us.RawCurrentMB, us.RawPeakMB
		}
		p.peakCG = math.Max(p.peakCG, math.Max(raw, peak))
		slice, stat := reader.JobMemoryStat(j.Handle.Unit)
		if slice == d.C.Slice {
			jobsMB += raw
		}
		if stat != nil {
			p.hasStat = true
			p.peakAnon = math.Max(p.peakAnon, stat.AnonMB)
			ws := raw - stat.InactiveFileMB
			if us.WorkingSet {
				ws = us.CurMB
			}
			p.peakWS = math.Max(p.peakWS, ws)
		}
	}
	for id, p := range m.profiles {
		if live[id] {
			continue
		}
		fields := logx.F{"job": id, "peak_cg_mb": p.peakCG, "peak_anon_mb": nil, "peak_ws_mb": nil, "shadow": d.Shadow}
		if p.label != "" {
			fields["label"] = p.label
		}
		if p.hasStat {
			fields["peak_anon_mb"], fields["peak_ws_mb"] = p.peakAnon, p.peakWS
		}
		logx.Event("job_mem_profile", fields)
		delete(m.profiles, id)
	}

	now := d.Now()
	if !m.lastSlice.IsZero() && now.Sub(m.lastSlice) < time.Minute {
		return
	}
	m.lastSlice = now
	cur, stat := reader.SliceMemoryStat(d.C.Slice)
	fields := logx.F{"available_mb": available, "slice": d.C.Slice, "slice_current_mb": cur,
		"slice_anon_mb": nil, "slice_file_mb": nil, "slice_inactive_file_mb": nil, "slice_shmem_mb": nil,
		"jobs_current_mb": jobsMB, "shadow": d.Shadow}
	if stat != nil {
		fields["slice_anon_mb"], fields["slice_file_mb"] = stat.AnonMB, stat.FileMB
		fields["slice_inactive_file_mb"], fields["slice_shmem_mb"] = stat.InactiveFileMB, stat.ShmemMB
	}
	logx.Event("mem_breakdown", fields)
}
