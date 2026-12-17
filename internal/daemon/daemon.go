// Package daemon is `ramroom daemon` (spec-ramd §4, spec-ramd-go §4, §7): every
// second it reads memory; when the machine is in danger it stops one thing at
// a time in the user's order; when a queued job has starved it frees idle
// things; it learns each job's recent usage and watches for runaway jobs.
package daemon

import (
	"fmt"
	"github.com/mcpware/ramroom/internal/msg"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/mcpware/ramroom/internal/config"
	"github.com/mcpware/ramroom/internal/events"
	"github.com/mcpware/ramroom/internal/logx"
	"github.com/mcpware/ramroom/internal/plat"
	"github.com/mcpware/ramroom/internal/queue"
	"github.com/mcpware/ramroom/internal/runner"
	"github.com/mcpware/ramroom/internal/sessions"
	"github.com/mcpware/ramroom/internal/state"
)

// Action is one thing the daemon did (or, in dry-run/shadow, would have done).
type Action struct {
	Kind        string  `json:"action,omitempty"`
	Tier        string  `json:"tier"`
	Target      string  `json:"target"`
	Why         string  `json:"why"`
	AvailBefore float64 `json:"avail_before_mb"`
	DryRun      bool    `json:"dry_run"`
	Error       string  `json:"error,omitempty"`
	At          float64 `json:"at"`
}

// Daemon is the long-running watcher.
type Daemon struct {
	strays    []plat.SliceUnit
	C         *config.Config
	P         plat.Platform
	S         *state.Store
	T         *sessions.Tracker
	Now       func() time.Time
	DryRun    bool // decide and log, never act
	Shadow    bool // like DryRun, and leave daemon.json/status.json/usage to the live daemon (spec-ramd-go §9.3)
	Once      bool
	streak    int
	nextAt    time.Time
	lastHK    time.Time
	lastClean time.Time // §13.5 hourly cleanup
	idleLog   time.Time
	stopping  map[string]time.Time // target -> when we asked it to stop
	procStop  map[string]plat.Proc // stop_first processes asked to stop gracefully (escalated later, QA #6)
	raised    map[int]int          // session pid -> oom adj we set
	recent    []Action
	memoryLog memoryLog
	usage     *usageTracker
	runaway   *runawayTracker
	loose     map[string]*looseJob // §7.1, refreshed every looseSampleS
	lastLoose float64
	Q         *queue.Server // spec-ramd-go §13.2; nil in a shadow daemon
	adm       *runner.Admitter
	manual    *manualRes         // §14.2
	coord     *coordState        // §12.2-12.3, experimental
	lastLive  []sessions.Session // the sessions housekeep last saw, for a status.json rewrite between housekeeps

	foreignSessions []sessions.Session
	foreignUnits    []plat.SliceUnit
}

// New builds a daemon.
func New(c *config.Config, p plat.Platform) *Daemon {
	s := state.New(c, p)
	d := &Daemon{C: c, P: p, S: s, T: sessions.NewTracker(c, p), Now: time.Now, DryRun: c.DryRun,
		stopping: map[string]time.Time{}, procStop: map[string]plat.Proc{}, raised: map[int]int{}, usage: newUsageTracker(), runaway: newRunawayTracker(), loose: map[string]*looseJob{}}
	d.coord = newCoord()
	d.manual = &manualRes{mb: map[string]float64{}, prog: map[string]queue.Progress{}}
	s.Manual = d.manual.get
	d.adm = &runner.Admitter{C: c, P: p, S: s}
	d.Q = queue.NewServer(d.adm)
	d.Q.Control = d.control
	d.Q.Rows = d.tableRows // spec-ramd-go §16.13 item 3
	d.Q.ETA = func(j *state.Job, pos int) float64 {
		if pos != 1 { // only the head's start can be worked out (§16.3)
			return 0
		}
		if p := d.adm.HeadPlan(j); p.Known && p.T > d.nowF() {
			return p.T
		}
		return 0
	}
	d.Q.Notify = func(e *queue.Entry, kind, text string) { // spec-ramd-go §12.4
		if e.Job.OwnerSession == "" {
			return
		}
		if err := events.Append(c.EventsFile(), events.Event{Session: e.Job.OwnerSession, Job: e.Job.ID, Label: e.Job.Label,
			Kind: kind, Text: text}); err != nil {
			logx.Event("error", logx.F{"where": "queue_notify", "job": e.Job.ID, "error": err.Error()})
		}
	}
	return d
}

// UseMemoryUsage makes admission read recent usage from this daemon's memory
// (spec-ramd-go §13.2). Not for a shadow daemon, which reads the live Python
// ramd's usage/ files instead.
func (d *Daemon) UseMemoryUsage() {
	d.S.Usage = d.usage.record
}

// queued is the waiting jobs in admission order. A shadow daemon has no queue
// of its own: it reads the live Python ramd's tickets so the side-by-side
// comparison (§9.3) still sees the same queue.
func (d *Daemon) queued() []state.Job {
	var out []state.Job
	if d.Shadow {
		for _, p := range d.S.Tickets() {
			if t, ok := state.ReadTicket(p); ok {
				out = append(out, *t)
			}
		}
		return out
	}
	for _, e := range d.Q.Snapshot() {
		out = append(out, *e.Job)
	}
	return out
}

func (d *Daemon) nowF() float64 { return float64(d.Now().UnixNano()) / 1e9 }

func (d *Daemon) mem() (plat.MemInfo, error) { return runner.Mem(d.C, d.P) }

func (d *Daemon) acting() bool { return !d.DryRun && !d.Shadow }

// done: we asked target to stop recently (do not ask again yet).
func (d *Daemon) done(key string) bool {
	t, ok := d.stopping[key]
	return ok && d.Now().Sub(t) < d.C.JobStopTimeout+30*time.Second
}

func (d *Daemon) act(tier, target, why string, fn func() error) *Action {
	return d.actF(tier, target, why, nil, fn)
}

// actF is act with extra fields for the kill log line.
func (d *Daemon) actF(tier, target, why string, extra logx.F, fn func() error) *Action {
	mi, _ := d.mem()
	a := Action{Tier: tier, Target: target, Why: why, AvailBefore: math.Round(mi.AvailMB), DryRun: !d.acting(),
		At: d.nowF()}
	if d.acting() {
		if err := fn(); err != nil {
			a.Error = err.Error()
		}
	}
	d.stopping[target] = d.Now()
	return d.recordAction(a, extra)
}

func (d *Daemon) recordAction(a Action, extra logx.F) *Action {
	a.Kind, _ = extra["action"].(string)
	d.recent = append(d.recent, a)
	// Keep the full 24-hour status window as well as the legacy recent tail.
	for len(d.recent) > 20 && d.recent[0].At < d.nowF()-86400 {
		d.recent = d.recent[1:]
	}
	f := logx.F{"tier": a.Tier, "target": a.Target, "why": a.Why, "avail_before_mb": a.AvailBefore,
		"dry_run": a.DryRun, "shadow": d.Shadow, "error": a.Error}
	for k, v := range extra {
		f[k] = v
	}
	logx.Event("kill", f)
	return &a
}

// --- stop_first (spec-ramd-go §4 step 1) ------------------------------------------------------

func normName(s string) string { return strings.TrimSuffix(strings.ToLower(s), ".exe") }

// procMatches: p is the main process of a process/args stop_first entry
// (spec-ramd-go §6.6). Chromium helpers (--type=...) follow their main process.
func procMatches(sf config.StopFirst, p plat.Proc) bool {
	return procMatch(sf, p, true)
}

// procMatch with mainOnly=false also takes helpers of a process entry (for
// oom_score_adj, where the renderers holding the memory matter most).
func procMatch(sf config.StopFirst, p plat.Proc, mainOnly bool) bool {
	if p.Zombie {
		return false
	}
	if sf.Process == "" && sf.Args == "" {
		return false
	}
	if sf.Process != "" && normName(p.Name) != normName(sf.Process) {
		return false
	}
	if sf.Browser && !config.IsBrowserName(p.Name) {
		return false
	}
	cmd := strings.Join(p.Args, " ")
	if strings.Contains(cmd, "--type=") {
		// a helper: never stopped on its own; for oom_score_adj it counts
		// with a process-name entry (it carries no automation flag itself)
		return !mainOnly && sf.Process != "" && sf.Args == ""
	}
	if sf.Args == "" {
		return true
	}
	for _, a := range strings.Split(sf.Args, "|") { // any one of them
		if a != "" && strings.Contains(cmd, a) {
			return true
		}
	}
	return false
}

func protected(sf config.StopFirst, now time.Time) (float64, bool) {
	if sf.ProtectUntilFile == "" {
		return 0, false
	}
	b, err := os.ReadFile(sf.ProtectUntilFile)
	if err != nil {
		return 0, false
	}
	var until float64
	if _, err := fmt.Sscan(strings.TrimSpace(string(b)), &until); err != nil {
		return 0, false
	}
	return until, float64(now.Unix()) < until
}

func usedMinAgo(sf config.StopFirst, now time.Time) float64 {
	if sf.LastUsedFile == "" {
		return math.Inf(1)
	}
	fi, err := os.Stat(sf.LastUsedFile)
	if err != nil {
		return math.Inf(1)
	}
	return now.Sub(fi.ModTime()).Minutes()
}

// inUse: why a "queue" entry counts as in use (so a starving queue must not stop it).
func (d *Daemon) inUse(sf config.StopFirst, startedMin float64) string {
	g := d.C.QueueGraceMin
	if startedMin < g {
		return fmt.Sprintf(msg.T("啱啱開咗 %.1f 分鐘（< %g）", "started %.1f min ago (< %g)"), startedMin, g)
	}
	if u := usedMinAgo(sf, d.Now()); u < g {
		return fmt.Sprintf(msg.T("%.1f 分鐘前仲有人用（< %g）", "used %.1f min ago (< %g)"), u, g)
	}
	return ""
}

func (d *Daemon) unitEntries() map[string]bool {
	out := map[string]bool{}
	for _, sf := range d.C.StopFirst {
		if sf.Unit != "" {
			out[sf.Unit] = true
		}
	}
	return out
}

// matchingProcs: main processes of a process entry. Chromium-family helpers
// (--type=...) follow their main process and are skipped; processes inside a
// registered unit belong to that entry instead (Python: "other Chrome").
func (d *Daemon) matchingProcs(sf config.StopFirst, procs []plat.Proc) []plat.Proc {
	units := d.unitEntries()
	var out []plat.Proc
	for _, p := range procs {
		if !procMatches(sf, p) {
			continue
		}
		if len(units) > 0 && units[d.P.UnitOfPID(p.PID)] {
			continue
		}
		out = append(out, p)
	}
	return out
}

// stopFirstStep tries entries in order. queue=true: the starving-queue path
// (only "queue" entries, only when not in use).
func (d *Daemon) stopFirstStep(procs []plat.Proc, queue bool) *Action {
	for _, sf := range d.C.StopFirst {
		if queue && sf.When != "queue" {
			continue
		}
		if until, ok := protected(sf, d.Now()); ok {
			logx.Event("stop_first_protected", logx.F{"name": sf.Name, "until": until})
			continue
		}
		if sf.Unit != "" {
			if d.done(sf.Unit) {
				continue
			}
			info := d.P.UnitInfo(sf.Unit)
			if !info.Active {
				continue
			}
			if queue {
				if why := d.inUse(sf, info.StartedMin); why != "" {
					continue
				}
			}
			unit := sf.Unit
			return d.act("1-stop-first", unit, sf.Name+msg.T("（用家登記：就爆先停）", " (registered by the user: stop first)"), func() error { return d.P.StopUnit(unit) })
		}
		for _, p := range d.matchingProcs(sf, procs) {
			key := fmt.Sprintf("proc-%d", p.PID)
			if d.done(key) {
				continue
			}
			if queue && d.inUse(sf, d.P.StartedMinAgo(p)) != "" { // QA #5: a just-started program is in use
				continue
			}
			pp := p
			d.procStop[key] = pp
			return d.act("1-stop-first", key, sf.Name+msg.T("：", ": ")+trunc(strings.Join(p.Args, " "), 80),
				func() error { return d.P.StopProc(pp.PID, pp.Start, false) })
		}
	}
	return nil
}

// stopFirstReclaimMB: what the queue path could free from stop_first entries.
func (d *Daemon) stopFirstReclaimMB(procs []plat.Proc) float64 {
	total := 0.0
	for _, sf := range d.C.StopFirst {
		if sf.When != "queue" {
			continue
		}
		if _, ok := protected(sf, d.Now()); ok {
			continue
		}
		if sf.Unit != "" {
			info := d.P.UnitInfo(sf.Unit)
			if info.Active && !d.done(sf.Unit) && d.inUse(sf, info.StartedMin) == "" {
				total += info.MB
			}
			continue
		}
		for _, p := range d.matchingProcs(sf, procs) {
			if d.inUse(sf, d.P.StartedMinAgo(p)) == "" {
				total += p.RSSMB
			}
		}
	}
	return total
}

// --- the ladder (spec-ramd §4, spec-ramd-go §4.2) ----------------------------------------------

// stopJob asks a ramroom job to stop: marker for its supervisor (restart if it
// can), a ctl request (the only graceful route on Windows), and the platform's
// own graceful stop.
func (d *Daemon) stopJob(j *state.Job, reason string) error {
	if err := d.S.MarkStopped(j.ID, reason); err != nil {
		return err
	}
	// spec-ramd-go §2.3: the request goes through ctl/<id>.json; the supervisor
	// stops the job the platform's way. Signalling it here as well made jobs get
	// several SIGTERMs (QA #17). Without a supervisor there is nobody to read the
	// request, so the daemon asks the platform directly.
	d.Thaw(j) // a frozen job must run its graceful-stop handler
	if err := d.S.WriteCtl(j.ID, state.Ctl{Action: "stop", Reason: reason}); err != nil {
		return err
	}
	if !d.S.SupervisorAlive(j) || strings.HasPrefix(j.Handle.Unit, "ramd-") { // legacy supervisors do not poll ctl/
		if err := d.P.Stop(j.Handle, false); err != nil && err != plat.ErrUnsupported {
			return err
		}
	}
	return nil
}

type cand struct {
	key  string
	job  *state.Job // nil = a unit not started through ramroom
	unit string
	mb   float64
	over float64
	age  float64
}

// Step tries the danger ladder in order. Queue starvation only uses tier 1.
func (d *Daemon) Step(maxTier int, queue bool) *Action {
	procs, _ := d.P.Procs()
	// 1. programs the user registered
	if a := d.stopFirstStep(procs, queue); a != nil {
		return a
	}
	if queue {
		return nil
	}
	// 2. idle Claude sessions, the one nobody talked to longest first; daily-work
	//    sessions only after every other one, and never for a queue (spec-ramd-go §4)
	if d.C.ReapIdleClaudeSessions {
		var cands []sessions.Session
		for _, s := range d.sessions(procs) {
			if d.T.Reapable(s) != "" || d.done(fmt.Sprintf("session-%d", s.PID)) {
				continue
			}
			if maxTier < 3 && d.T.IsDaily(s) {
				continue
			}
			cands = append(cands, s)
		}
		sort.SliceStable(cands, func(a, b int) bool {
			da, db := d.T.IsDaily(cands[a]), d.T.IsDaily(cands[b])
			if da != db {
				return !da
			}
			return cands[a].TalkAgeMin > cands[b].TalkAgeMin
		})
		if len(cands) > 0 {
			s := cands[0]
			why := fmt.Sprintf(msg.T("%.0f 分鐘冇人同佢講嘢，idle %.0f 分鐘，%.0fMB", "nobody talked to it for %.0f min, idle %.0f min, %.0f MB"), s.TalkAgeMin, s.StatusAgeMin, s.MB)
			hard := maxTier >= 3 // emergency: kill (no SessionEnd spike); queue wait: graceful
			return d.act("2-idle-session", fmt.Sprintf("session-%d", s.PID), s.Name+msg.T("：", ": ")+why,
				func() error { return d.T.Reap(s, why, false, hard) })
		}
	}
	if maxTier >= 2 && d.C.ReapIdleCodex {
		busy := map[string]bool{}
		for _, j := range d.S.RunningJobs() {
			busy[j.Owner] = true
		}
		for _, j := range d.queued() {
			busy[j.Owner] = true
		}
		for _, s := range d.T.Codex(procs) {
			key := fmt.Sprintf("codex-%d", s.PID)
			if busy[key] || d.done(key) {
				continue
			}
			return d.act("2-idle-codex", key, s.Name, func() error { return d.T.CloseCodex(s) })
		}
	}
	if maxTier < 3 {
		return nil
	}
	// 3. ramroom jobs with checkpoints; 4. everything else. Within a tier the one
	//    most over its own reservation goes first, newest first on a tie (spec-ramd-go §4);
	//    jobs admitted on the shared buffer before that, newest first (§16.13 item 2).
	var cs []cand
	jobsByUnit := map[string]*state.Job{}
	for _, j := range d.S.RunningJobs() {
		if d.done(j.ID) {
			continue
		}
		cur, _ := d.S.Cur(j)
		cs = append(cs, cand{key: j.ID, job: j, mb: cur, over: cur - d.S.ReservedMB(j), age: d.nowF() - j.AdmittedAt})
		if j.Handle.Unit != "" {
			jobsByUnit[j.Handle.Unit] = j
		}
	}
	for _, u := range d.sliceUnits() { // Linux: units in the slice not started through ramroom
		// a ramroom-* scope nobody has registered (its leader exited and left children
		// behind) is stopped like any other unit, as the Python daemon does (QA #4, §18.4)
		if jobsByUnit[u.Unit] != nil || d.C.NeverStopUnits[u.Unit] || d.done(u.Unit) {
			continue
		}
		cs = append(cs, cand{key: u.Unit, unit: u.Unit, mb: u.MB, over: u.MB, age: u.StartedAge})
	}
	var ckpt, rest []cand
	for _, c := range cs {
		if c.job != nil && c.job.Checkpoint {
			ckpt = append(ckpt, c)
		} else {
			rest = append(rest, c)
		}
	}
	for _, tier := range []struct {
		name string
		pool []cand
	}{{"3-checkpoint-job", ckpt}, {"4-job", rest}} {
		if len(tier.pool) == 0 {
			continue
		}
		sort.SliceStable(tier.pool, func(a, b int) bool {
			x, y := tier.pool[a], tier.pool[b]
			rx, ry := x.job != nil && x.job.Restart, y.job != nil && y.job.Restart
			if rx != ry { // spec-ramd-go §4: jobs that restart by themselves go before checkpoint-only ones
				return rx
			}
			px, py := x.job != nil && x.job.Pooled, y.job != nil && y.job.Pooled
			if px != py { // §16.13 item 2: admitted on the shared buffer, so stopped first
				return px
			}
			if px && x.age != y.age {
				return x.age < y.age // the newest admitted first
			}
			if x.over != y.over {
				return x.over > y.over
			}
			return x.age < y.age
		})
		c := tier.pool[0]
		owner := msg.T("（唔係經 ramroom 開）", "(not started through ramroom)")
		if c.job != nil {
			owner = c.job.Owner
		}
		why := fmt.Sprintf(msg.T("用多過自己預留最多（多咗 %.0fMB），用緊 %.0fMB，owner %s", "most over its own reservation (by %.0f MB), using %.0f MB, owner %s"), c.over, c.mb, owner)
		var extra logx.F
		if c.job != nil && c.job.Pooled {
			why = fmt.Sprintf(msg.T("用公共緩衝入場，同一級入面先停（最新入場嘅最先），行咗 %.0f 秒，用緊 %.0fMB，owner %s", "admitted on the shared buffer, so stopped first in its tier (newest first); running %.0f s, using %.0f MB, owner %s"), c.age, c.mb, owner)
			extra = logx.F{"pooled": true, "rule": "pooled_first", "age_s": math.Round(c.age), "over_mb": math.Round(c.over)}
		}
		tierName := tier.name
		if c.job != nil {
			j := c.job
			return d.actF(tierName, j.ID, j.Label+msg.T("：", ": ")+why, extra, func() error {
				return d.stopJob(j, msg.T("RAM 唔夠（", "not enough RAM (")+tierName+msg.T("）", ")"))
			})
		}
		unit := c.unit
		return d.act(tierName, unit, why, func() error { return d.P.StopUnit(unit) })
	}
	return nil
}

// --- starving queue (spec-ramd §4 排隊太耐) -------------------------------------------------------

type starved struct {
	Job       string  `json:"job"`
	Label     string  `json:"label"`
	Owner     string  `json:"owner"`
	WaitedMin float64 `json:"waited_min"`
	ShortMB   float64 `json:"short_mb"`
}

func (d *Daemon) queueStarved(mi plat.MemInfo) *starved {
	qd := d.queued()
	if len(qd) == 0 {
		return nil
	}
	head := qd[0]
	// More memory cannot clear a CPU or disk wait.
	if head.Prio == 3 && !d.adm.IsFastLane(&head) && d.adm.BackgroundWait() != "" {
		return nil
	}
	q := head.QueuedAt
	if q == 0 {
		q = head.Created
	}
	waited := (d.nowF() - q) / 60
	if waited < d.C.QueueReapMin {
		return nil
	}
	buffer := d.S.BufferMB(d.S.RunningJobs()) // the same shared buffer admission uses (spec-ramd-go §16.13)
	// Reclaiming memory outside the jobs slice cannot raise its own limit.
	if room, ok := d.P.SliceRoomMB(d.C.Slice, d.C.SliceBudgetMB); ok && room < buffer+head.NeedMB {
		return nil
	}
	short := d.C.FloorMB + head.NeedMB - (mi.AvailMB - buffer)
	if short <= 0 || mi.Pressure >= d.C.PressureLimit {
		return nil
	}
	return &starved{Job: head.ID, Label: head.Label, Owner: head.Owner, WaitedMin: math.Round(waited*10) / 10,
		ShortMB: math.Round(short)}
}

// queueReclaimMB: what tier 1 could free for a queue (spec-ramd-go §4): if
// everything together would not make room, stop nothing.
func (d *Daemon) queueReclaimMB() float64 {
	procs, _ := d.P.Procs()
	return d.stopFirstReclaimMB(procs)
}

// --- runaway (spec-ramd-go §7) ------------------------------------------------------------------

func (d *Daemon) jobFrozen(id string) bool {
	if !d.acting() {
		return d.runaway.simulatedFrozen[id]
	}
	return d.runaway.frozen[id]
}

// Thaw unfreezes a job if we froze it.
func (d *Daemon) Thaw(j *state.Job) {
	if d.runaway.frozen[j.ID] {
		if err := d.P.Freeze(j.Handle, false); err == nil {
			delete(d.runaway.frozen, j.ID)
			d.saveFrozen()
			logx.Event("thaw", logx.F{"job": j.ID})
		}
	}
}

// saveFrozen keeps the frozen set on disk, so a daemon that died without
// thawing (killed, crashed) is undone by the next one (QA 2026-11-27 #16).
func (d *Daemon) saveFrozen() {
	if !d.acting() {
		return
	}
	ids := make([]string, 0, len(d.runaway.frozen))
	for id := range d.runaway.frozen {
		ids = append(ids, id)
	}
	if err := state.WriteJSON(d.C.FrozenFile(), ids); err != nil {
		logx.Event("error", logx.F{"where": "save_frozen", "error": err.Error()})
	}
}

// thawLeftovers: jobs a previous daemon froze and never thawed.
func (d *Daemon) thawLeftovers() {
	var ids []string
	if !state.ReadJSON(d.C.FrozenFile(), &ids) || len(ids) == 0 {
		return
	}
	for _, j := range d.S.RunningJobs() {
		for _, id := range ids {
			if j.ID == id {
				err := d.P.Freeze(j.Handle, false)
				logx.Event("thaw_leftover", logx.F{"job": j.ID, "error": errStr(err)})
			}
		}
	}
	state.WriteJSON(d.C.FrozenFile(), []string{})
}

func (d *Daemon) checkRunaway(jobs []*state.Job, mi plat.MemInfo, now float64, danger bool) {
	for _, j := range jobs {
		usage := d.S.MeasuredUsage(j)
		cur := usage.CurMB
		hit, why := false, ""
		if usage.OK {
			d.runaway.add(j.ID, now, cur)
			if cur > runawayReservationFactor*d.S.ReservedMB(j) {
				hit, why = d.runaway.judge(j.ID, now, mi.AvailMB, d.C)
			}
		}
		was := d.runaway.flagged[j.ID]
		if !hit {
			if was {
				delete(d.runaway.flagged, j.ID)
				logx.Event("runaway_cleared", logx.F{"job": j.ID, "label": j.Label})
			}
			continue
		}
		if was {
			continue
		}
		d.runaway.flagged[j.ID] = true
		d.runaway.why[j.ID] = why
		if !d.C.GuardedEmergency {
			if procs, err := d.P.Procs(); err == nil { // §7.1: the kernel kills it before an idle session
				d.raiseOOM(j.ID, d.jobProcs(j, procs))
			}
		}
		if d.C.GuardedEmergency || d.C.RunawayAction != "act" {
			logx.Event("runaway_observed", logx.F{"job": j.ID, "label": j.Label, "owner": j.Owner, "why": why,
				"cur_mb": math.Round(cur)})
			continue
		}
		logx.Event("runaway", logx.F{"job": j.ID, "label": j.Label, "owner": j.Owner, "why": why, "cur_mb": math.Round(cur),
			"shadow": d.Shadow})
		if d.acting() {
			events.Append(d.C.EventsFile(), events.Event{Session: j.OwnerSession, Job: j.ID, Label: j.Label, Kind: "runaway",
				Text: fmt.Sprintf(msg.T("呢個 job 好似失控：%s。就爆嗰陣佢會第一個被停。要停佢：`ramroom stop %s`。", "this job looks like a runaway: %s. If memory runs out it is stopped first. To stop it now: `ramroom stop %s`."), why, j.ID)})
		}
	}
	// spec-ramd-go §7: freeze flagged jobs once free memory is below the floor but it
	// is not yet dangerous. Never a job we have asked to stop: it must be able to
	// run its SIGTERM handler and save (QA 2026-11-27 #1).
	if d.C.GuardedEmergency || d.C.RunawayAction != "act" || mi.AvailMB > d.C.FloorMB || danger {
		return
	}
	for _, j := range jobs {
		if !d.runaway.flagged[j.ID] || d.jobFrozen(j.ID) || d.done(j.ID) {
			continue
		}
		if !d.acting() {
			if d.P.SupportsFreeze() {
				d.runaway.simulatedFrozen[j.ID] = true
				logx.Event("freeze", logx.F{"job": j.ID, "dry_run": true})
			}
			continue
		}
		err := d.P.Freeze(j.Handle, true)
		if err == plat.ErrUnsupported { // Windows: notify only (spec-ramd-go §2.4)
			continue
		}
		logx.Event("freeze", logx.F{"job": j.ID, "label": j.Label, "error": errStr(err)})
		if err == nil {
			d.runaway.frozen[j.ID] = true
			d.saveFrozen()
			events.Append(d.C.EventsFile(), events.Event{Session: j.OwnerSession, Job: j.ID, Label: j.Label, Kind: "frozen",
				Text: fmt.Sprintf(msg.T("可用 RAM 跌到 %.0fMB，ramroom 凍結咗呢個失控 job（冇殺，記憶體仲喺度）。`ramroom thaw %s` 繼續，`ramroom stop %s` 停。", "free RAM fell to %.0f MB, so ramroom paused this runaway job (not killed; its memory is kept). `ramroom thaw %s` continues it, `ramroom stop %s` ends it."),
					mi.AvailMB, j.ID, j.ID)})
		}
	}
}

func errStr(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// --- orphans: job alive, supervisor gone (spec-ramd-go §2.3) -----------------------------------

func (d *Daemon) reapOrphans(jobs []*state.Job) {
	for _, j := range jobs {
		if d.S.SupervisorAlive(j) || !d.P.Alive(j.Handle) {
			continue
		}
		key := "orphan-" + j.ID
		if d.done(key) {
			continue
		}
		logx.Event("orphan_job", logx.F{"job": j.ID, "label": j.Label, "handle": j.Handle, "shadow": d.Shadow})
		if d.acting() && !d.C.GuardedEmergency {
			d.P.Stop(j.Handle, true)
		}
		d.stopping[key] = d.Now()
	}
}

// escalate force-stops jobs, and registered programs (QA #6, spec-ramd-go §4.2
// "先溫和停再硬停"), that ignored a graceful stop for JobStopTimeout.
func (d *Daemon) escalate(jobs []*state.Job) {
	for key, p := range d.procStop {
		t, ok := d.stopping[key]
		if !ok {
			delete(d.procStop, key)
			continue
		}
		if d.Now().Sub(t) < d.C.JobStopTimeout {
			continue
		}
		delete(d.procStop, key)
		if !d.P.ProcAlive(p.PID, p.Start) {
			continue
		}
		logx.Event("force_stop_program", logx.F{"pid": p.PID, "name": p.Name, "shadow": d.Shadow})
		if d.acting() {
			d.P.StopProc(p.PID, p.Start, true)
		}
	}
	for _, j := range jobs {
		t, ok := d.stopping[j.ID]
		if !ok || d.Now().Sub(t) < d.C.JobStopTimeout+5*time.Second || !d.P.Alive(j.Handle) {
			continue
		}
		key := "force-" + j.ID
		if d.done(key) {
			continue
		}
		logx.Event("force_stop", logx.F{"job": j.ID, "label": j.Label, "shadow": d.Shadow})
		if d.acting() {
			d.P.Stop(j.Handle, true)
		}
		d.stopping[key] = d.Now()
	}
}

// --- main loop ---------------------------------------------------------------------------------

// Tick is one second of the daemon.
func (d *Daemon) Tick() *Action {
	if d.S.ReadDir != "" {
		d.readShadowStatus()
	}
	mi, err := d.mem()
	if err != nil {
		logx.Event("error", logx.F{"where": "memory", "error": err.Error()})
		return nil
	}
	danger := mi.AvailMB <= d.C.HardMB || (mi.AvailMB <= d.C.FloorMB && mi.Pressure >= d.C.PressureLimit)
	if danger || mi.Pressure >= d.C.PressureLimit {
		d.adm.NotePressure()
	}
	if danger {
		d.streak++
	} else {
		d.streak = 0
	}
	emergency := d.streak >= d.C.Consecutive
	if !d.Shadow {
		state.WriteJSON(d.C.DaemonFile(), state.DaemonState{T: d.nowF(), Emergency: emergency, AvailMB: math.Round(mi.AvailMB),
			Pressure: mi.Pressure, Streak: d.streak, PID: os.Getpid(), Platform: d.P.Name()})
	}
	jobs := d.S.RunningJobs()
	now := d.nowF()
	observed := d.usage.sample(d, jobs, now)
	if observed != nil {
		d.memoryLog.sample(d, jobs, observed, mi.AvailMB)
	}
	live := map[string]bool{}
	for _, j := range jobs {
		live[j.ID] = true
	}
	for id := range d.runaway.simulatedFrozen {
		if !live[id] {
			delete(d.runaway.simulatedFrozen, id)
		}
	}
	d.manual.prune(live)
	d.checkRunaway(jobs, mi, now, danger)
	d.checkLoose(jobs, mi, now)
	d.reapOrphans(jobs)
	d.escalate(jobs)

	var action *Action
	switch {
	case emergency && !d.Now().Before(d.nextAt):
		rule := "floor+pressure"
		if mi.AvailMB <= d.C.HardMB {
			rule = "hard"
		}
		logx.Event("danger", logx.F{"available_mb": math.Round(mi.AvailMB), "pressure": mi.Pressure, "streak": d.streak,
			"rule": rule, "shadow": d.Shadow})
		action = d.culpritStep(jobs, now, mi.AvailMB)
		if action == nil {
			action = d.Step(4, false)
		}
		if action != nil {
			d.nextAt = d.Now().Add(d.C.Settle)
		} else if d.Now().Sub(d.idleLog) > time.Minute {
			logx.Event("danger_nothing_to_kill", logx.F{"available_mb": math.Round(mi.AvailMB), "pressure": mi.Pressure})
			d.idleLog = d.Now()
		}
	case !emergency && !d.Now().Before(d.nextAt):
		if st := d.queueStarved(mi); st != nil {
			reclaim := d.queueReclaimMB()
			enough := reclaim >= st.ShortMB
			if enough {
				action = d.Step(1, true)
			}
			f := logx.F{"job": st.Job, "label": st.Label, "owner": st.Owner, "waited_min": st.WaitedMin,
				"short_mb": st.ShortMB, "reclaim_mb": math.Round(reclaim), "enough": enough, "shadow": d.Shadow}
			if action != nil {
				f["acted"] = true
				logx.Event("queue_starved", f)
				d.nextAt = d.Now().Add(d.C.Settle)
			} else if d.Now().Sub(d.idleLog) > time.Minute {
				f["acted"] = false
				if !enough {
					f["note"] = msg.T("收晒登記咗嘅程式都唔夠位，唔停任何嘢", "registered programs would not make room; stopping nothing")
				} else {
					f["note"] = msg.T("冇登記咗嘅程式可以收", "no registered program to free")
				}
				logx.Event("queue_starved", f)
				d.idleLog = d.Now()
			}
		}
	}
	if d.Now().Sub(d.lastHK) >= d.C.Housekeep {
		d.lastHK = d.Now()
		if d.Q != nil {
			d.Q.TakeChanged() // housekeep writes status.json with the queue as it is
		}
		d.housekeep(mi, jobs)
	} else if d.Q != nil && !d.Shadow && d.Q.TakeChanged() {
		// front-end QA N3: status.json used to show the queue only every
		// Housekeep (30 s), so `ramroom status` right after a job queued said 0
		jobs = d.S.RunningJobs()
		d.writeStatus(mi, jobs, d.lastLive)
		logx.Event("status_refresh", logx.F{"why": "queue_changed", "queued": len(d.Q.Snapshot()), "running": len(jobs)})
	}
	return action
}

func (d *Daemon) housekeep(mi plat.MemInfo, jobs []*state.Job) {
	d.strays = d.S.StrayUnits(jobs, d.sliceUnits())
	for _, u := range d.strays {
		logx.Event("stray_unit", logx.F{"unit": u.Unit, "mb": u.MB, "age_s": u.StartedAge, "reserved_mb": 0, "shadow": d.Shadow})
	}
	procs, _ := d.P.Procs()
	if d.acting() {
		changed := 0
		units := d.unitEntries()
		for _, p := range procs {
			match := units[d.P.UnitOfPID(p.PID)]
			for _, sf := range d.C.StopFirst {
				if procMatch(sf, p, false) {
					match = true
				}
			}
			if match && d.P.SetOOMAdj(p.PID, d.C.OOMAdjStopFirst) {
				changed++
			}
		}
		if changed > 0 {
			logx.Event("oom_adj_stop_first", logx.F{"processes": changed, "value": d.C.OOMAdjStopFirst})
		}
	}
	live := d.sessions(procs)
	d.lastLive = live
	if d.C.Coord && !d.Shadow { // §12: notes of conversations that are gone, expired messages
		ls, owners := map[string]bool{}, map[string]bool{}
		for _, x := range live {
			ls[x.SessionID] = true
		}
		for _, j := range jobs {
			owners[j.OwnerSession], owners[j.Owner] = true, true
		}
		d.coordHousekeep(ls, owners)
	}
	if d.acting() && d.C.ReapIdleClaudeSessions {
		for _, s := range live {
			if d.T.Reapable(s) == "" {
				adj := d.C.OOMAdjIdleSession
				if d.T.IsDaily(s) {
					adj = d.C.OOMAdjDailyIdleSession
				}
				if d.P.SetOOMAdj(s.PID, adj) {
					d.raised[s.PID] = adj
					logx.Event("oom_adj", logx.F{"pid": s.PID, "name": s.Name, "value": adj})
				}
			} else if _, ok := d.raised[s.PID]; ok {
				d.P.SetOOMAdj(s.PID, 0)
				delete(d.raised, s.PID)
				logx.Event("oom_adj", logx.F{"pid": s.PID, "name": s.Name, "value": 0, "why": "no longer idle"})
			}
		}
	}
	for k, t := range d.stopping {
		if d.Now().Sub(t) >= d.C.JobStopTimeout+30*time.Second {
			delete(d.stopping, k)
		}
	}
	if !d.Shadow {
		d.S.Cleanup()
		d.writeStatus(mi, jobs, live)
		if d.lastClean.IsZero() || d.Now().Sub(d.lastClean) >= time.Hour { // spec-ramd-go §13.4-13.5
			d.lastClean = d.Now()
			removed := d.S.CleanStale()
			trimmed := events.Trim(d.C.StateDir, d.C.EventsFile(), 1<<20, 24*time.Hour, d.Now())
			if removed > 0 || trimmed {
				logx.Event("cleanup", logx.F{"removed_files": removed, "events_trimmed": trimmed})
			}
		}
	}
}

// Status is status.json (read by `ramroom status`).
type Status struct {
	BufferMB   float64           `json:"buffer_mb"`
	Strays     []plat.SliceUnit  `json:"stray_units,omitempty"`
	T          float64           `json:"t"`
	Platform   string            `json:"platform"`
	AvailMB    float64           `json:"available_mb"`
	TotalMB    float64           `json:"total_mb"`
	LimitMB    float64           `json:"limit_mb,omitempty"` // cgroup limit (spec-ramd-go §16.11)
	SwapFreeMB float64           `json:"swap_free_mb"`
	Pressure   float64           `json:"pressure"`
	PressName  string            `json:"pressure_name"`
	Jobs       []map[string]any  `json:"jobs"`
	Queue      []map[string]any  `json:"queue"`
	SliceUnits []plat.SliceUnit  `json:"slice_units"`
	Sessions   []map[string]any  `json:"sessions"`
	Recent     []Action          `json:"recent_kills"`
	Runaway    map[string]string `json:"runaway"`
}

func (d *Daemon) writeStatus(mi plat.MemInfo, jobs []*state.Job, live []sessions.Session) {
	st := Status{Strays: d.strays, T: d.nowF(), Platform: d.P.Name(), AvailMB: math.Round(mi.AvailMB), TotalMB: math.Round(mi.TotalMB),
		LimitMB: math.Round(mi.LimitMB), SwapFreeMB: math.Round(mi.SwapFreeMB), Pressure: mi.Pressure, PressName: mi.PressureName,
		SliceUnits: d.P.SliceUnits(d.C.Slice), Recent: d.recent, Runaway: map[string]string{}}
	st.BufferMB = math.Round(d.S.BufferMB(jobs))
	for _, j := range jobs {
		cur, _ := d.S.Cur(j)
		st.Jobs = append(st.Jobs, map[string]any{"id": j.ID, "owner": j.Owner, "label": j.Label, "need_mb": j.NeedMB,
			"admitted_at": j.AdmittedAt, "checkpoint": j.Checkpoint, "restart": j.Restart, "mb": math.Round(cur),
			"reserved_mb": math.Round(d.S.ReservedMB(j)), "detached": j.Detached, "frozen": d.runaway.frozen[j.ID],
			"trend": d.S.Trend(j), "over_reserved_mb": math.Round(d.S.OverReservedMB(j)), "pooled": j.Pooled}) // §16.13
	}
	for _, t := range d.queued() {
		st.Queue = append(st.Queue, map[string]any{"id": t.ID, "owner": t.Owner, "label": t.Label, "need_mb": t.NeedMB,
			"prio": t.Prio, "created": t.Created, "queued_at": t.QueuedAt})
	}
	for _, s := range live {
		why := d.T.Reapable(s)
		st.Sessions = append(st.Sessions, map[string]any{"pid": s.PID, "name": s.Name, "status": s.Status,
			"status_age_min": s.StatusAgeMin, "talk_age_min": s.TalkAgeMin, "mb": s.MB, "reapable": why == "",
			"why_not": why})
	}
	for id, why := range d.runaway.why {
		if d.runaway.flagged[id] {
			st.Runaway[id] = why
		}
	}
	if err := state.WriteFileAtomic(filepath.Join(d.C.StateDir, "BOARD.md"), []byte(Board(st, d.S.RecentExits()))); err != nil {
		logx.Event("error", logx.F{"where": "write_board", "error": err.Error()})
	}
	if err := state.WriteJSON(d.C.StatusFile(), st); err != nil {
		logx.Event("error", logx.F{"where": "write_status", "error": err.Error()})
	}
}

// Run loops until SIGTERM/SIGINT. Only one daemon runs: it holds daemon.lock
// (a shadow daemon does not take it).
func (d *Daemon) Run() error {
	if d.S.ReadDir != "" {
		if !d.Shadow {
			return fmt.Errorf("--read-state requires --shadow")
		}
		if err := checkShadowDirs(d.C.StateDir, d.S.ReadDir); err != nil {
			return err
		}
	}
	if err := d.C.EnsureDirs(); err != nil {
		return err
	}
	if !d.Shadow {
		rel, ok, _ := d.S.TryLock(d.C.DaemonLock())
		if !ok {
			logx.Event("daemon_already_running", nil)
			return fmt.Errorf("another ramroom daemon is running")
		}
		defer rel()
	}
	if d.acting() {
		d.thawLeftovers()
	}
	if !d.Shadow {
		var prev struct {
			Recent []Action `json:"recent_kills"`
		}
		if state.ReadJSON(d.C.StatusFile(), &prev) {
			d.recent = prev.Recent
		}
		d.UseMemoryUsage()
	}
	if !d.Shadow && !d.Once { // spec-ramd-go §13.2: the queue lives here
		if err := d.C.EnsureSocketDir(); err != nil {
			return err
		}
		l, err := queue.Listen(d.C.SocketFile())
		if err != nil {
			return fmt.Errorf("cannot open the queue socket %s: %w", d.C.SocketFile(), err)
		}
		qstop := make(chan struct{})
		go d.Q.Serve(l)
		go d.Q.Loop(d.C.CheckInterval, qstop)
		defer func() {
			close(qstop)
			l.Close()
			d.Q.Close()
			os.Remove(d.C.SocketFile())
			if dir := filepath.Dir(d.C.SocketFile()); dir != d.C.StateDir { // front-end QA N2
				logx.Event("socket_dir_cleanup", logx.F{"dir": dir, "removed": d.C.RemoveSocketDir()})
			}
		}()
	}
	logx.Event("daemon_start", logx.F{"dry_run": d.DryRun, "shadow": d.Shadow, "floor_mb": d.C.FloorMB,
		"hard_mb": d.C.HardMB, "unknown_need_mb": d.C.UnknownNeedMB, "total_mb": d.C.TotalMB, "pressure_limit": d.C.PressureLimit, "platform": d.P.Name(),
		"reap_idle_sessions": d.C.ReapIdleClaudeSessions, "stop_first": len(d.C.StopFirst), "runaway": d.C.RunawayAction, "guarded_emergency": d.C.GuardedEmergency, "socket": d.C.SocketFile()})
	stop := make(chan os.Signal, 2)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	for {
		func() {
			defer func() {
				if r := recover(); r != nil { // a bug in one tick must never stop the watcher
					logx.Event("error", logx.F{"where": "tick", "panic": fmt.Sprint(r)})
				}
			}()
			d.Tick()
		}()
		if d.Once {
			break
		}
		select {
		case <-stop:
			d.thawAll()
			logx.Event("daemon_stop", nil)
			return nil
		case <-time.After(d.C.CheckInterval):
		}
	}
	return nil
}

// thawAll: a stopping daemon must not leave jobs frozen (membrake resumes
// every frozen job on SIGTERM).
func (d *Daemon) thawAll() {
	for _, j := range d.S.RunningJobs() {
		d.Thaw(j)
	}
}

func trunc(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
