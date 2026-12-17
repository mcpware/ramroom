package daemon

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/mcpware/ramroom/internal/logx"
	"github.com/mcpware/ramroom/internal/msg"
	"github.com/mcpware/ramroom/internal/plat"
	"github.com/mcpware/ramroom/internal/state"
)

type culprit struct {
	Target      string   `json:"target"`
	Usage       float64  `json:"usage_mb"`
	Reservation *float64 `json:"reservation_mb"`
	Growth      float64  `json:"growth_mb"`
	Seconds     float64  `json:"growth_s"`
	Frozen      bool     `json:"frozen"`
	job         *state.Job
	loose       *looseJob
}

// Only Tick's confirmed danger path calls culpritStep (§17.3).
func (d *Daemon) culpritStep(jobs []*state.Job, now, availMB float64) *Action {
	var candidates []culprit
	for _, j := range jobs {
		// In guarded mode managed jobs stay on the normal checkpoint-aware ladder.
		if d.C.GuardedEmergency {
			break
		}
		s := d.runaway.samples[j.ID]
		if len(s) == 0 || s[len(s)-1][0] != now || d.done(j.ID) {
			continue
		}
		mb := s[len(s)-1][1]
		reserved := d.S.ReservedMB(j)
		delta, elapsed := growth(s, 60)
		frozen := d.jobFrozen(j.ID)
		if mb > reserved && (frozen || delta > 0 && elapsed > 0) {
			candidates = append(candidates, culprit{j.ID, mb, &reserved, delta, elapsed, frozen, j, nil})
		}
	}
	for k, lj := range d.loose {
		if !d.runaway.flagged[k] || d.done(k) || !d.P.ProcAlive(lj.root.PID, lj.root.Start) {
			continue
		}
		samples := d.runaway.samples[k]
		if len(samples) < 2 {
			continue
		}
		delta, elapsed := growth(samples, 60)
		if d.C.GuardedEmergency && (d.C.RunawayAction != "act" || delta < d.C.RunawayMinGrowthMB || lj.mb < d.C.FloorMB || now-samples[len(samples)-1][0] > looseSampleS+1 || !d.safeLoose(lj)) {
			continue
		}
		if delta > 0 && elapsed > 0 {
			candidates = append(candidates, culprit{k, lj.mb, nil, delta, elapsed, false, nil, lj})
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Usage == candidates[j].Usage {
			return candidates[i].Target < candidates[j].Target
		}
		return candidates[i].Usage > candidates[j].Usage
	})
	c := candidates[0]
	extra := logx.F{"usage_mb": c.Usage, "reservation_mb": c.Reservation, "growth_mb": c.Growth, "growth_s": c.Seconds, "candidates": candidates}
	if lj := c.loose; lj != nil {
		why := fmt.Sprintf(msg.T("失控（%s），冇經 ramroom，pid %d %s", "runaway (%s), not started through ramroom, pid %d %s"),
			d.runaway.why[c.Target], lj.big.PID, trunc(strings.Join(lj.big.Args, " "), 60))
		extra["action"] = "stop"
		return d.actF("0-runaway", c.Target, why, extra, func() error { return d.stopLoose(lj) })
	}
	j := c.job
	why := fmt.Sprintf(msg.T("%s 用量超出預留，%.0f 秒升咗 %.0fMB", "%s is over its reservation and in %.0f s grew by %.0f MB"), j.Label, c.Seconds, c.Growth)
	// A freeze retains memory. Keep freeze decisions out of stop-timeout escalation.
	if !c.Frozen && (d.acting() || d.P.SupportsFreeze()) {
		a := Action{Tier: "0-runaway", Target: j.ID, Why: why, AvailBefore: math.Round(availMB), DryRun: !d.acting(), At: now}
		if !d.acting() {
			d.runaway.simulatedFrozen[j.ID] = true
			extra["action"] = "freeze"
			return d.recordAction(a, extra)
		}
		err := d.P.Freeze(j.Handle, true)
		if err != plat.ErrUnsupported {
			if err == nil {
				d.runaway.frozen[j.ID] = true
				d.saveFrozen()
			}
			extra["action"] = "freeze"
			a.Error = errStr(err)
			return d.recordAction(a, extra)
		}
	}
	if c.Frozen {
		why = fmt.Sprintf(msg.T("%s 已凍結，用量仍然超出預留", "%s is frozen and still over its reservation"), j.Label)
	}
	if !d.acting() {
		delete(d.runaway.simulatedFrozen, j.ID)
	}
	extra["action"] = "stop"
	return d.actF("0-runaway", j.ID, why, extra, func() error {
		return d.stopJob(j, why)
	})
}
