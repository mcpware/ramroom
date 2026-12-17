package daemon

import (
	"fmt"
	"github.com/mcpware/ramroom/internal/msg"
	"math"
	"sort"
	"sync"

	"github.com/mcpware/ramroom/internal/config"
	"github.com/mcpware/ramroom/internal/plat"
	"github.com/mcpware/ramroom/internal/state"
)

// usageTracker: spec-ramd §3.5c (11-23). Per running job, the highest usage
// in each UsageSample bucket over the last PeakWindow, kept in memory and read
// by admission through Store.Usage (spec-ramd-go §13.2: no more usage/ files;
// the queue that admits runs in this same process). If the platform keeps a peak (cgroup
// memory.peak, Job Object peak) and it rose since the last read, the interval
// reached exactly that peak (catches sub-second spikes); otherwise the higher
// of the two current reads. The first read counts the lifetime peak as now.
type usageTracker struct {
	mu      sync.Mutex // the queue goroutine reads while the tick writes
	jobs    map[string]*usageRec
	cleaned bool
}

type usageRec struct {
	t           float64 // last sample
	since       float64
	samples     [][2]float64
	bucketStart float64
	lastCur     float64
	lastPeak    float64
	wsPeak      *float64
	lifetime    float64
}

func newUsageTracker() *usageTracker { return &usageTracker{jobs: map[string]*usageRec{}} }

// record is Store.Usage.
func (u *usageTracker) record(id string) (*state.UsageRecord, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	r, ok := u.jobs[id]
	if !ok {
		return nil, false
	}
	return &state.UsageRecord{T: r.t, Since: r.since, Samples: append([][2]float64(nil), r.samples...), Lifetime: r.lifetime}, true
}

func (u *usageTracker) sample(d *Daemon, jobs []*state.Job, now float64) map[string]plat.Usage {
	u.mu.Lock()
	defer u.mu.Unlock()
	var observed map[string]plat.Usage
	if d.P.Name() == "linux-systemd" {
		observed = make(map[string]plat.Usage, len(jobs))
	}
	live := map[string]bool{}
	for _, j := range jobs {
		live[j.ID] = true
		us := d.S.MeasuredUsage(j)
		if !us.OK {
			continue
		}
		if observed != nil && j.Handle.Mode == "systemd" {
			observed[j.ID] = us
		}
		r, ok := u.jobs[j.ID]
		var high float64
		switch {
		case !ok:
			r = &usageRec{since: now}
			u.jobs[j.ID] = r
			high = math.Max(us.CurMB, us.PeakMB)
		case us.PeakMB > 0 && r.lastPeak > 0 && us.PeakMB > r.lastPeak:
			high = us.PeakMB
		default:
			high = math.Max(us.CurMB, r.lastCur)
		}
		if us.WorkingSet && (r.wsPeak == nil || us.CurMB > *r.wsPeak) {
			v := us.CurMB
			r.wsPeak = &v
		}
		r.lastCur, r.lastPeak, r.t = us.CurMB, us.PeakMB, now
		r.lifetime = math.Max(r.lifetime, math.Max(high, us.PeakMB))
		if len(r.samples) > 0 && now-r.bucketStart < d.C.UsageSample.Seconds() {
			last := &r.samples[len(r.samples)-1]
			last[0], last[1] = now, math.Max(last[1], high)
		} else {
			r.bucketStart = now
			r.samples = append(r.samples, [2]float64{now, high})
		}
		cut := now - d.C.PeakWindow.Seconds() - d.C.UsageSample.Seconds()
		k := 0
		for k < len(r.samples) && r.samples[k][0] < cut {
			k++
		}
		r.samples = r.samples[k:]
	}
	for id := range u.jobs {
		if !live[id] {
			delete(u.jobs, id)
		}
	}
	if !d.Shadow && !u.cleaned { // usage/ files left by an older version
		u.cleaned = true
		for _, id := range d.S.UsageIDs() {
			d.S.RemoveUsage(id)
		}
	}
	return observed
}

// runawayTracker: spec-ramd-go §7. One sample per job per tick, kept for the
// window plus a minute.
type runawayTracker struct {
	samples         map[string][][2]float64
	flagged         map[string]bool
	frozen          map[string]bool
	simulatedFrozen map[string]bool
	why             map[string]string
}

func newRunawayTracker() *runawayTracker {
	return &runawayTracker{samples: map[string][][2]float64{}, flagged: map[string]bool{}, frozen: map[string]bool{},
		simulatedFrozen: map[string]bool{}, why: map[string]string{}}
}

func (r *runawayTracker) add(id string, now, mb float64) {
	s := append(r.samples[id], [2]float64{now, mb})
	cut := now - 600 // generous; judge() looks back at most the window + 60 s
	k := 0
	for k < len(s) && s[k][0] < cut {
		k++
	}
	r.samples[id] = s[k:]
}

// at returns the sample closest to time t, if one is within 5 s of it.
func at(s [][2]float64, t float64) (float64, bool) {
	best, bestD := 0.0, math.Inf(1)
	for _, x := range s {
		if dd := math.Abs(x[0] - t); dd < bestD {
			best, bestD = x[1], dd
		}
	}
	return best, bestD <= 5
}

const (
	runawayReservationFactor = 1.2 // spec §17.4 判斷值
	fastWindowSeconds        = 30
	fastFillSeconds          = 120 // spec §17.4 判斷值
)

// growth compares the latest reading with the closest sample at the start
// of the interval. A young item uses its first reading and actual elapsed time.
func growth(samples [][2]float64, seconds float64) (delta, elapsed float64) {
	if len(samples) < 2 {
		return 0, 0
	}
	last := samples[len(samples)-1]
	target := last[0] - seconds
	i := sort.Search(len(samples), func(i int) bool { return samples[i][0] >= target })
	if i > 0 && target-samples[i-1][0] <= samples[i][0]-target {
		i--
	}
	return last[1] - samples[i][1], last[0] - samples[i][0]
}

// The fast rule projects the last 30 seconds. For the window rule, all three must hold.
//  1. every minute of the last window higher than the minute before (no plateau);
//  2. total growth over the window ≥ RunawayMinGrowthMB;
//  3. at the last minute's rate, free memory runs out within RunawayFillWithin.
func (r *runawayTracker) judge(id string, now, availMB float64, c *config.Config) (bool, string) {
	s := r.samples[id]
	if len(s) > 0 && now-s[0][0] >= fastWindowSeconds {
		delta, elapsed := growth(s, fastWindowSeconds)
		if elapsed > 0 && delta > 0 && availMB*elapsed <= delta*fastFillSeconds {
			return true, fmt.Sprintf(msg.T("快規則：每分鐘升 %.0fMB，照咁 %.1f 分鐘食晒可用嘅 %.0fMB", "fast rule: growing %.0f MB per minute, exhausting free memory in %.1f min (%.0f MB free)"), delta*60/elapsed, availMB*elapsed/delta/60, availMB)
		}
	}
	win := c.RunawayWindow.Seconds()
	steps := int(math.Round(win / 60))
	if steps < 1 {
		steps = 1
	}
	stepLen := win / float64(steps)
	pts := make([]float64, steps+1)
	for i := 0; i <= steps; i++ {
		v, ok := at(s, now-win+float64(i)*stepLen)
		if !ok {
			return false, ""
		}
		pts[i] = v
	}
	for i := 1; i <= steps; i++ {
		if pts[i] <= pts[i-1] {
			return false, ""
		}
	}
	growth := pts[steps] - pts[0]
	if growth < c.RunawayMinGrowthMB {
		return false, ""
	}
	ratePerMin := (pts[steps] - pts[steps-1]) / (stepLen / 60)
	if ratePerMin <= 0 {
		return false, ""
	}
	fillMin := availMB / ratePerMin
	if fillMin > c.RunawayFillWithin.Minutes() {
		return false, ""
	}
	return true, fmt.Sprintf(msg.T("窗口規則：%.0f 秒內一路升咗 %.0fMB，而家每分鐘升 %.0fMB，照咁 %.1f 分鐘食晒可用嘅 %.0fMB", "window rule: over %.0f s it grew without pause by %.0f MB, now %.0f MB per minute; at this rate free memory runs out in %.1f min (%.0f MB free)"),
		win, growth, ratePerMin, fillMin, availMB)
}
