// Package runner is `ramroom run` (spec-ramd §3, spec-ramd-go §3): admission,
// launch, supervision until the job ends, restart after a stop or OOM kill.
package runner

import (
	"fmt"
	"github.com/mcpware/ramroom/internal/msg"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/shlex"

	"github.com/mcpware/ramroom/internal/config"
	"github.com/mcpware/ramroom/internal/logx"
	"github.com/mcpware/ramroom/internal/plat"
	"github.com/mcpware/ramroom/internal/sessions"
	"github.com/mcpware/ramroom/internal/state"
)

// ExitTimeout: EX_TEMPFAIL, gave up waiting in the queue (--max-wait).
const ExitTimeout = 75

// ExitNoDaemon: EX_UNAVAILABLE, no ramroom daemon could be reached or started
// (spec-ramd-go §13.2).
const ExitNoDaemon = 69

// ExitNotConfigured: EX_CONFIG, ramroom has not been set up (spec-ramd-go §6.1).
const ExitNotConfigured = 78

var sizeRE = regexp.MustCompile(`(?i)^\s*([\d.]+)\s*([KMGT]?)i?B?\s*$`)

// ParseSizeMB parses "800M", "3G", "1.5GiB", a bare number = MB.
func ParseSizeMB(s string) (float64, bool, error) {
	if s == "" {
		return 0, false, nil
	}
	m := sizeRE.FindStringSubmatch(s)
	if m == nil {
		return 0, false, fmt.Errorf("bad size %q (use e.g. 800M, 3G)", s)
	}
	n, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, false, fmt.Errorf("bad size %q", s)
	}
	switch strings.ToUpper(m[2]) {
	case "K":
		n /= 1024
	case "G":
		n *= 1024
	case "T":
		n *= 1048576
	}
	return n, true, nil
}

var wrappers = map[string]bool{"nice": true, "ionice": true, "env": true, "nohup": true, "time": true, "setsid": true, "unshare": true,
	"stdbuf": true, "chrt": true, "taskset": true}

var assignRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
var digitsRE = regexp.MustCompile(`^\d+$`)
var pythonRE = regexp.MustCompile(`^python[\d.]*$`)

func base(s string) string {
	s = strings.ReplaceAll(s, `\`, "/")
	b := s[strings.LastIndex(s, "/")+1:]
	return strings.TrimSuffix(b, ".exe")
}

// DeriveVariant is the whole command, normalized the same way as DeriveLabel
// (environment assignments and wrappers dropped, the heavy part of a `bash -c`
// line taken); arguments are kept as they are and the directory is not part
// of it (spec-ramd-go §16.12). "" when nothing is left.
func DeriveVariant(argv []string) string {
	toks := normalizeArgv(argv)
	out := make([]string, len(toks))
	for i, t := range toks {
		if strings.ContainsAny(t, " \t\n") || t == "" { // keep `a "b c"` apart from `a b c`
			t = strconv.Quote(t)
		}
		out[i] = t
	}
	return strings.Join(out, " ")
}

// DeriveLabel is a stable name for "this kind of command", used to learn its
// peak (spec-ramd §3.1). Same rules as the Python ramd.
func DeriveLabel(argv []string) string {
	toks := normalizeArgv(argv)
	if len(toks) == 0 {
		return "unknown"
	}
	b := base(toks[0])
	if pythonRE.MatchString(b) {
		rest := toks[1:]
		for j := 0; j < len(rest); j++ {
			if rest[j] == "-m" && j+1 < len(rest) {
				return "python -m " + rest[j+1]
			}
			if strings.HasSuffix(rest[j], ".py") {
				return base(rest[j])
			}
		}
		return "python"
	}
	switch b {
	case "npm", "pnpm", "yarn", "cargo", "go", "make":
		if len(toks) > 1 {
			sub := toks[1]
			if toks[1] == "run" && len(toks) > 2 {
				sub = toks[2]
			}
			return b + " " + sub
		}
	}
	return b
}

// normalizeArgv: the preprocessing DeriveLabel and DeriveVariant share.
func normalizeArgv(argv []string) []string {
	toks := append([]string(nil), argv...)
	if len(toks) >= 3 && (base(toks[0]) == "bash" || base(toks[0]) == "sh") && toks[1] == "-c" {
		if sp, err := shlex.Split(toks[2]); err == nil {
			toks = sp
		} else {
			toks = strings.Fields(toks[2])
		}
		// first heavy simple command of a compound line ("cd x && python3 y.py | tee" -> python3 y.py)
		isSep := func(t string) bool { return t == "&&" || t == "||" || t == ";" || t == "|" }
		hasSep := false
		for _, t := range toks {
			if isSep(t) {
				hasSep = true
				break
			}
		}
		if hasSep {
			var parts [][]string
			var cur []string
			for _, t := range toks {
				if isSep(t) {
					parts = append(parts, cur)
					cur = nil
				} else {
					cur = append(cur, t)
				}
			}
			parts = append(parts, cur)
			toks = parts[0]
			for _, p := range parts {
				if len(p) > 0 && !map[string]bool{"cd": true, "export": true, "source": true, ".": true, "echo": true}[p[0]] {
					toks = p
					break
				}
			}
		}
	}
	i := 0
	for i < len(toks) {
		t := toks[i]
		b := base(t)
		if wrappers[b] {
			i++
			for i < len(toks) && strings.HasPrefix(toks[i], "-") {
				opt := toks[i]
				i++
				if opt == "--" {
					break
				}
				switch b {
				case "time":
					if opt == "-o" || opt == "--output" || opt == "-f" || opt == "--format" {
						i++
					}
				case "unshare":
					switch opt {
					case "--map-user", "--map-group", "--map-users", "--map-groups", "--propagation", "--setgroups", "-R", "--root", "-w", "--wd", "-S", "--setuid", "-G", "--setgid", "--monotonic", "--boottime":
						i++
					}
				}
			}
			if b == "taskset" {
				i++
			}
			continue
		}
		if assignRE.MatchString(t) {
			i++
			continue
		}
		if strings.HasPrefix(t, "-") || digitsRE.MatchString(t) { // options of a wrapper (nice -n 10)
			i++
			continue
		}
		if b == "timeout" {
			i += 2
			continue
		}
		if (b == "uv" || b == "poetry" || b == "pipenv") && i+1 < len(toks) && toks[i+1] == "run" {
			i += 2
			continue
		}
		break
	}
	if i >= len(toks) {
		return nil
	}
	return toks[i:]
}

var unsafeRE = regexp.MustCompile(`[^A-Za-z0-9_.-]`)

func safe(s string, n int) string {
	s = strings.Trim(unsafeRE.ReplaceAllString(s, "_"), "_.-")
	if s == "" {
		s = "x"
	}
	if len(s) > n {
		s = s[:n]
	}
	return s
}

// UnitName for systemd mode (the Python ramd's scheme with the ramroom- prefix).
func UnitName(j *state.Job) string {
	return fmt.Sprintf("ramroom-%s-%s-%s.scope", safe(j.Owner, 24), safe(j.Label, 24), j.ID)
}

// Admitter decides admission. Caller holds the admission lock.
type Admitter struct {
	C          *config.Config
	P          plat.Platform
	S          *state.Store
	pressureAt atomic.Int64    // daemon tick and queue run concurrently
	lastStart  time.Time       // guarded by queue admission lock
	logged     map[string]bool // logOnce
}

// IsFastLane: spec-ramd §3.4c. Only a known need counts, so a never-seen
// command keeps using the normal queue; a label's highest peak taken for
// arguments never seen does not count either (spec-ramd-go §16.12).
func (a *Admitter) IsFastLane(j *state.Job) bool {
	return j.NeedKnown && j.NeedMB <= a.C.FastLaneMaxMB && j.NeedSource != "label_max"
}

// IsDaily: spec-ramd §3 4d. An agent job (not human, not service) started
// inside one of DailyDirs.
func IsDaily(c *config.Config, cwd, owner string) bool {
	if owner == "human" || owner == "service" {
		return false
	}
	return sessions.InDirs(cwd, c.DailyDirs)
}

// Mem returns the machine's memory with test overrides applied.
func Mem(c *config.Config, p plat.Platform) (plat.MemInfo, error) {
	mi, err := p.Memory()
	// On this host, the 4 GiB reserve protects the desktop. The 16 GiB
	// memory.high check is separate. Never close desktop apps for slice pressure.
	if c.GuardedEmergency && p.Name() == "linux-systemd" && c.Slice == "agents.slice" && mi.HostAvailableMB > 0 && mi.LimitMB > 0 {
		if _, ok := p.SliceRoomMB(c.Slice, c.SliceBudgetMB); ok {
			mi.AvailMB, mi.LimitMB = mi.HostAvailableMB, 0
		}
	}
	if v, ok := config.TestValue(c.TestAvailableMB); ok {
		mi.AvailMB, err = v, nil
	}
	if v, ok := config.TestValue(c.TestPressure); ok {
		mi.Pressure = v
	}
	return mi, err
}

type admissionMemory struct {
	plat.MemInfo
	floor, hard float64
}

func (m admissionMemory) afterFreeing(freed float64) float64 {
	available := m.AvailMB + freed
	if m.ClientLimit != nil && m.LimitMB > 0 {
		available = math.Min(available, m.LimitMB)
	}
	return available
}

// A process-group budget belongs to this request, including re-evaluations
// and backfill estimates. Global daemon memory and thresholds stay shared.
func (a *Admitter) jobMemory(j *state.Job) (admissionMemory, error) {
	host, err := Mem(a.C, a.P)
	mi := admissionMemory{MemInfo: host, floor: a.C.FloorMB, hard: a.C.HardMB}
	if err != nil || j.ClientLimit == nil {
		return mi, err
	}
	limit := j.ClientLimit
	if p, ok := a.P.(plat.WorkloadMemory); ok {
		limit = p.ClientBudget(j.ClientPID, j.ClientStart, mi.TotalMB, limit)
	}
	if limit != nil {
		mi.AvailMB = math.Min(mi.AvailMB, limit.RoomMB)
		mi.ClientLimit, mi.LimitMB = limit, limit.LimitMB
		mi.floor, mi.hard = a.C.Thresholds(limit.LimitMB)
	}
	return mi, nil
}

func (a *Admitter) sliceRoom() (float64, bool) {
	return a.P.SliceRoomMB(a.C.Slice, a.C.SliceBudgetMB)
}

// TryAdmitFast: spec-ramd §3.4c. Ignore queue order, reservations, pressure
// and FloorMB; keep HardMB free; never start while the daemon is stopping things.
func (a *Admitter) TryAdmitFast(j *state.Job) string {
	mi, err := a.jobMemory(j)
	if err != nil {
		return msg.T("讀唔到 RAM：", "cannot read memory: ") + err.Error()
	}
	if mi.AvailMB-j.NeedMB < mi.hard {
		return fmt.Sprintf(msg.T("快線都唔夠位：可用 %.0fMB − 呢個 job %.0fMB，要留 ≥%.0fMB", "no room even in the fast lane: %.0f MB free − this job %.0f MB, must keep ≥%.0f MB"), mi.AvailMB, j.NeedMB, mi.hard)
	}
	if room, ok := a.sliceRoom(); ok && room-j.NeedMB < 0 {
		return fmt.Sprintf(msg.T("%s 已經滿：剩 %.0fMB − 呢個 job %.0fMB", "%s is full: %.0f MB left − this job %.0f MB"), a.C.Slice, room, j.NeedMB)
	}
	if a.S.Emergency() {
		return msg.T("ramroom daemon 正喺度停嘢（危險狀態）", "the ramroom daemon is stopping things (memory is in danger)")
	}
	j.AdmitAvailMB, j.AdmitUnspentMB, j.AdmitBufferMB, j.Pooled = math.Round(mi.AvailMB), 0, 0, false
	return ""
}

// NotePressure starts a short recovery window after the last high reading.
func (a *Admitter) NotePressure() { a.pressureAt.Store(a.S.Now().UnixNano()) }

func (a *Admitter) recovering() bool {
	stamp := a.pressureAt.Load()
	if stamp == 0 {
		return false
	}
	age := a.S.Now().Sub(time.Unix(0, stamp))
	return age >= 0 && age < 10*time.Second && (age < 3*time.Second || a.S.Now().Sub(a.lastStart) < 3*time.Second)
}

// TryAdmit returns "" if j may start now, else why it must wait (spec-ramd §3.5).
func (a *Admitter) TryAdmit(j *state.Job) string {
	if a.IsFastLane(j) {
		return a.TryAdmitFast(j)
	}
	mi, err := a.jobMemory(j)
	if err != nil {
		return msg.T("讀唔到 RAM：", "cannot read memory: ") + err.Error()
	}
	if mi.Pressure >= a.C.PressureLimit || mi.AvailMB <= mi.hard {
		a.NotePressure()
	}
	dailyLane := j.Daily && j.NeedMB <= a.C.DailyLaneMaxMB
	unspent, buffer := 0.0, 0.0
	holder := ""
	if !dailyLane { // §3 4d: daily work is judged on real free room
		running := a.S.RunningJobs()
		unspent, buffer, holder = a.S.Charges(running)
	}
	headroom := mi.AvailMB - buffer - j.NeedMB
	if headroom < mi.floor {
		return fmt.Sprintf(msg.T("RAM 唔夠：可用 %.0fMB%s − 呢個 job %.0fMB = %.0fMB，要留 ≥%.0fMB", "not enough RAM: %.0f MB free%s − this job %.0f MB = %.0f MB, must keep ≥%.0f MB"),
			mi.AvailMB, bufferTerm(buffer), j.NeedMB, headroom, mi.floor)
	}
	sliceRoom, haveSlice := a.sliceRoom()
	if haveSlice && sliceRoom-buffer-j.NeedMB < 0 {
		return fmt.Sprintf(msg.T("%s 位唔夠：上限剩 %.0fMB%s − 呢個 job %.0fMB", "not enough room in %s: %.0f MB left under its limit%s − this job %.0f MB"), a.C.Slice, sliceRoom, bufferTerm(buffer), j.NeedMB)
	}
	if mi.Pressure >= a.C.PressureLimit {
		return fmt.Sprintf(msg.T("記憶體壓力高：%s=%.1f ≥ %.0f", "memory pressure is high: %s=%.1f ≥ %.0f"), mi.PressureName, mi.Pressure, a.C.PressureLimit)
	}
	if a.S.Emergency() {
		return msg.T("ramroom daemon 正喺度停嘢（危險狀態）", "the ramroom daemon is stopping things (memory is in danger)")
	}
	if a.recovering() {
		return msg.T("記憶體壓力啱啱回落，等幾秒再開工", "memory pressure just eased, spacing out starts")
	}
	// spec-ramd-go §16.13 item 2: the old rule (the sum of every unspent
	// reservation) would have refused it, the shared buffer admits it
	j.Pooled = mi.AvailMB-unspent-j.NeedMB < mi.floor || (haveSlice && sliceRoom-unspent-j.NeedMB < 0)
	j.AdmitAvailMB, j.AdmitUnspentMB, j.AdmitBufferMB = math.Round(mi.AvailMB), math.Round(unspent), math.Round(buffer)
	if dailyLane {
		j.Lane = "daily"
	}
	if j.Pooled {
		logx.Event("pooled", logx.F{"job": j.ID, "label": j.Label, "need_mb": j.NeedMB, "avail_mb": math.Round(mi.AvailMB),
			"buffer_mb": math.Round(buffer), "unspent_sum_mb": math.Round(unspent), "floor_mb": mi.floor,
			"buffer_job": holder})
	}
	return ""
}

// bufferTerm is the shared buffer in the wait line, in plain words (front-end
// QA S3: "shared buffer" alone read as something else); "" when it is 0.
func bufferTerm(buffer float64) string {
	if math.Round(buffer) <= 0 {
		return ""
	}
	return fmt.Sprintf(msg.T(" − 行緊嘅工作預留咗但未用嘅 %.0fMB（公共緩衝）", " − %.0f MB reserved by running jobs, not used yet (shared buffer)"), buffer)
}

// BackfillBlocker: spec-ramd §3.4b. A job not at the head may start early only
// if it is small and nobody ahead has a higher priority. "" = may backfill.
// Since spec-ramd-go §16.3 the size limit only applies while the head's start
// time T is unknown (prioBlocker is the part that always applies).
func (a *Admitter) BackfillBlocker(j *state.Job, prio int, aheadPrios []int) string {
	if j.NeedMB > a.C.BackfillMaxMB {
		return a.sizeBlocker(j)
	}
	return prioBlocker(prio, aheadPrios)
}

func (a *Admitter) sizeBlocker(j *state.Job) string {
	return fmt.Sprintf(msg.T("前面仲有人排緊（呢個 job 要 %.0fMB，大過插隊上限 %.0fMB）", "others are ahead in the queue (this job needs %.0f MB, more than the %.0f MB that may skip ahead)"), j.NeedMB, a.C.BackfillMaxMB)
}

func prioBlocker(prio int, aheadPrios []int) string {
	for _, ap := range aheadPrios {
		if ap < prio {
			return msg.T("前面有優先嘅 job 排緊（human／重開），唔插隊", "a higher-priority job (a person's, or a restart) is ahead; not skipping it")
		}
	}
	return ""
}

// Decide is one queue entry's turn (queue.Decider; the rules the clients used
// to apply themselves, spec-ramd §3.4-3.5): the head, and fast-lane jobs, are
// judged on room alone; anyone else may only backfill (spec-ramd-go §16.3).
// head is the first job still waiting (j itself when pos == 1).
// HeadInfeasible (queue): j cannot start even after every running ramroom job ends (§16.3 item 5).
func (a *Admitter) HeadInfeasible(j *state.Job) bool {
	_, ok := a.headInfeasible(j)
	return ok
}

func (a *Admitter) Decide(j *state.Job, prio, pos int, aheadPrios []int, head *state.Job) string {
	if prio == 3 && !a.IsFastLane(j) {
		if reason := a.BackgroundWait(); reason != "" {
			return reason
		}
	}
	if reason := a.siblingWait(j); reason != "" {
		return reason
	}
	if head == nil {
		head = j
	}
	if pos == 1 || a.IsFastLane(j) {
		reason := a.TryAdmit(j)
		if reason == "" && pos > 1 {
			logx.Event("fast_lane", logx.F{"job": j.ID, "label": j.Label, "need_mb": j.NeedMB, "pos": pos})
		}
		if reason != "" && pos == 1 && !a.IsFastLane(j) {
			if inf, ok := a.headInfeasible(j); ok {
				reason += inf.text(j)
			} else {
				reason += a.headHints(j)
			}
		}
		return reason
	}
	if reason := prioBlocker(prio, aheadPrios); reason != "" {
		return reason
	}
	// §16.3 item 5: a head that cannot start even with every ramroom job gone
	// waits for other programs, not for this job: no (a)/(b), no 20-minute rule
	if _, ok := a.headInfeasible(head); ok && head != j {
		reason := a.TryAdmit(j)
		if reason == "" {
			logx.Event("backfill", logx.F{"job": j.ID, "label": j.Label, "need_mb": j.NeedMB, "pos": pos, "rule": "head_infeasible",
				"head": head.ID, "head_need_mb": head.NeedMB, "head_eta": "unknown", "own_eta": a.ownEnd(j, a.now())})
		}
		return reason
	}
	now := a.now()
	if waited := (now - head.QueuedAt) / 60; head.QueuedAt > 0 && waited >= a.C.HeadMaxWaitMin {
		a.logOnce("starve:"+head.ID, "backfill_closed", logx.F{"head": head.ID, "head_label": head.Label,
			"waited_min": math.Round(waited*10) / 10, "head_max_wait_min": a.C.HeadMaxWaitMin})
		return fmt.Sprintf(msg.T("隊頭（%s）已經等咗 %.0f 分鐘（上限 %.0f 分鐘），唔再俾人插隊", "the head of the queue (%s) has waited %.0f min (limit %.0f min); nobody may skip ahead of it any more"),
			head.Label, waited, a.C.HeadMaxWaitMin)
	}
	plan := a.HeadPlan(head)
	room, _ := a.freeRoom(j)
	rule, why := a.backfillRule(j, head, plan, now)
	if rule == "" {
		return why + shrinkHint(a.maxBackfill(j, head, plan, now, room), j.NeedMB)
	}
	reason := a.TryAdmit(j)
	if reason == "" {
		logx.Event("backfill", logx.F{"job": j.ID, "label": j.Label, "need_mb": j.NeedMB, "pos": pos, "rule": rule,
			"head": head.ID, "head_need_mb": head.NeedMB, "head_eta": plan.etaField(), "own_eta": a.ownEnd(j, now)})
		return ""
	}
	return reason + shrinkHint(a.maxBackfill(j, head, plan, now, room), j.NeedMB)
}

func (a *Admitter) now() float64 { return float64(a.S.Now().UnixNano()) / 1e9 }

// logOnce writes an event the first time key is seen, so a decision taken
// every second shows in the log once (spec-ramd-go §13.4).
func (a *Admitter) logOnce(key, kind string, f logx.F) {
	if a.logged == nil || len(a.logged) > 1000 {
		a.logged = map[string]bool{}
	}
	if a.logged[key] {
		return
	}
	a.logged[key] = true
	logx.Event(kind, f)
}

// --- §16.1 A: estimate from similar labels ---------------------------------------------

// Need is a job's estimated memory and where the number came from.
type Need struct {
	MB     float64
	Known  bool
	Source string // declared / learned / similar / unknown
	Ref    string // similar: the words the similar labels share
}

// interpreters: a label starting with one of these says nothing about the
// job's size, so only labels sharing the first two words count as similar
// (spec-ramd-go §16.1, judgment).
func isInterpreter(word string) bool {
	b := base(word)
	return pythonRE.MatchString(b) || b == "node" || b == "bash" || b == "sh"
}

// Similar is an estimate taken from similar labels (spec-ramd-go §16.1).
type Similar struct {
	MB     float64
	Ref    string // the shared words
	Tier   int    // 1 = first two words, 2 = first word
	Labels int    // how many labels the median was taken over
}

// SimilarNeedMB: for a label never seen, the median over similar labels of
// each one's highest recent peak; tier 1 = same first two words, tier 2 =
// same first word (one-word labels go straight to tier 2; interpreters never
// use it). Copied from hostslot internal/store/store.go:93-125.
func SimilarNeedMB(l state.Learned, label string) (Similar, bool) {
	words := strings.Fields(label)
	if len(words) == 0 {
		return Similar{}, false
	}
	match := func(n int) (Similar, bool) {
		ref := strings.Join(words[:n], " ")
		var maxes []float64
		for k, st := range l {
			if k == label || st == nil || len(st.Peaks) == 0 {
				continue
			}
			kw := strings.Fields(k)
			if len(kw) < n || strings.Join(kw[:n], " ") != ref {
				continue
			}
			m := 0.0
			for _, p := range st.Peaks {
				m = math.Max(m, p)
			}
			maxes = append(maxes, m)
		}
		if len(maxes) == 0 {
			return Similar{}, false
		}
		sort.Float64s(maxes)
		med := maxes[len(maxes)/2]
		if len(maxes)%2 == 0 {
			med = (maxes[len(maxes)/2-1] + maxes[len(maxes)/2]) / 2
		}
		return Similar{MB: med, Ref: ref, Tier: 3 - n, Labels: len(maxes)}, true
	}
	// An interpreter followed by an option ("python -m <mod>", "node --x") says nothing
	// about the job's size: tier 1 would pool every module, as broad as tier 2.
	if isInterpreter(words[0]) && len(words) >= 2 && strings.HasPrefix(words[1], "-") {
		return Similar{}, false
	}
	if len(words) >= 2 {
		if s, ok := match(2); ok {
			return s, true
		}
	}
	if isInterpreter(words[0]) {
		return Similar{}, false
	}
	return match(1)
}

// Estimate is a new job's need (spec-ramd-go §16.12): (1) this whole command's
// p90; (2) else the label's highest peak ever kept (arguments never seen may
// need more than all before); (3) else similar labels (§16.1); (4) else
// UnknownNeedMB. --mem is taken when larger until a variant has three peaks (§18.2).
func (a *Admitter) Estimate(label, variant string, declared float64, hasDeclared bool) Need {
	base := Need{MB: a.C.UnknownNeedMB, Source: "unknown"}
	if peaks := a.S.VariantPeaks(label, variant); len(peaks) > 0 {
		v := state.Percentile(peaks, a.C.PeakPctl)
		base = Need{MB: v, Known: true, Source: "variant"}
		logx.Event("estimate_variant", logx.F{"label": label, "variant": variant, "variant_mb": math.Round(v), "declared_mb": declared})
		if len(peaks) >= overrideMinRecords {
			return base
		}
	} else if m, ok := a.S.LabelMaxMB(label); ok {
		// known (measured for this label) but no fast lane: IsFastLane only trusts step (1)
		base = Need{MB: m, Known: true, Source: "label_max", Ref: label}
		logx.Event("estimate_label_max", logx.F{"label": label, "variant": variant, "label_max_mb": math.Round(m), "declared_mb": declared})
	} else if sim, ok := SimilarNeedMB(a.S.LearnedAll(), label); ok {
		// not "known": the label itself was never seen, so no fast lane (spec-ramd
		// §3.4c) and no checkpoint note (spec-ramd-go §3 item 6) from a guess
		base = Need{MB: sim.MB, Source: "similar", Ref: sim.Ref}
		logx.Event("estimate_similar", logx.F{"label": label, "similar_mb": math.Round(sim.MB), "ref": sim.Ref,
			"tier": sim.Tier, "labels": sim.Labels, "declared_mb": declared})
	} else if !hasDeclared {
		w := strings.Fields(label)
		logx.Event("estimate_unknown", logx.F{"label": label, "need_mb": a.C.UnknownNeedMB,
			"interpreter": len(w) > 0 && isInterpreter(w[0])})
	}
	if hasDeclared && (base.Source == "unknown" || declared >= base.MB) {
		return Need{MB: declared, Known: true, Source: "declared"}
	}
	if hasDeclared { // similar above --mem: still a number someone gave
		base.Known = true
	}
	return base
}

// NeedSourceText says where a need came from, e.g. "估計 2.1 GB（參考相似工作
// go test）" (spec-ramd-go §16.1); "" for sources that need no explanation.
func NeedSourceText(source, ref string, mb float64) string {
	switch source {
	case "similar":
		return fmt.Sprintf(msg.T("估計 %.1f GB（參考相似工作 %s）", "estimated %.1f GB (from similar jobs: %s)"), mb/1024, ref)
	case "sibling":
		return fmt.Sprintf(msg.T("估計 %.1f GB（同類工作而家用緊）", "estimated %.1f GB (what a job of the same kind uses now)"), mb/1024)
	case "learned":
		return fmt.Sprintf(msg.T("估計 %.1f GB（以前 20 次）", "estimated %.1f GB (last 20 runs)"), mb/1024)
	case "variant": // spec-ramd-go §16.12
		return fmt.Sprintf(msg.T("估計 %.1f GB（呢條指令以前用過）", "estimated %.1f GB (this command used it before)"), mb/1024)
	case "label_max":
		return fmt.Sprintf(msg.T("估計 %.1f GB（%s 以前最高，呢組參數未見過）", "estimated %.1f GB (the most %s ever used; these arguments are new)"), mb/1024, ref)
	}
	return ""
}

// --- §16.2 B: a new label's jobs do not start together ---------------------------------

// siblingWait: a job whose label has no peak at all (learned or similar) and
// no --mem waits while another job of the same label runs, until that one
// ends with a peak or has run UnknownSiblingWaitS; then it uses the learned
// peak or that job's current use. Copied from membrake src/queue.rs:635-641.
// "" = no reason to wait (j's need may have been updated).
func (a *Admitter) siblingWait(j *state.Job) string {
	if j.NeedKnown || j.NeedSource != "unknown" {
		return ""
	}
	if v, ok := a.S.VariantNeedMB(j.Label, j.Variant); ok { // the first one ended while this one waited (§16.12 order)
		logx.Event("sibling_release", logx.F{"job": j.ID, "label": j.Label, "why": "variant", "need_mb": math.Round(v),
			"old_need_mb": j.NeedMB})
		j.NeedMB, j.NeedKnown, j.NeedSource = math.Round(v), true, "variant"
		return ""
	}
	if m, ok := a.S.LabelMaxMB(j.Label); ok {
		logx.Event("sibling_release", logx.F{"job": j.ID, "label": j.Label, "why": "label_max", "need_mb": math.Round(m),
			"old_need_mb": j.NeedMB})
		j.NeedMB, j.NeedKnown, j.NeedSource, j.NeedRef = math.Round(m), true, "label_max", j.Label
		return ""
	}
	now := a.now()
	var young []*state.Job
	oldCur, oldID := 0.0, ""
	for _, r := range a.S.RunningJobs() {
		if r.Label != j.Label || r.ID == j.ID {
			continue
		}
		if now-r.AdmittedAt >= a.C.UnknownSiblingWaitS {
			if cur, _ := a.S.Cur(r); cur >= oldCur {
				oldCur, oldID = cur, r.ID
			}
			continue
		}
		young = append(young, r)
	}
	if oldID != "" { // one has run long enough: its use now is the estimate
		if oldCur > 0 {
			logx.Event("sibling_release", logx.F{"job": j.ID, "label": j.Label, "why": "waited", "sibling": oldID,
				"need_mb": math.Round(oldCur), "old_need_mb": j.NeedMB, "wait_s": a.C.UnknownSiblingWaitS})
			j.NeedMB, j.NeedSource = math.Round(oldCur), "sibling"
		} else {
			logx.Event("sibling_release", logx.F{"job": j.ID, "label": j.Label, "why": "waited_no_usage", "sibling": oldID,
				"need_mb": j.NeedMB})
		}
		return ""
	}
	if len(young) == 0 {
		return ""
	}
	a.logOnce("sibling:"+j.ID, "sibling_wait", logx.F{"job": j.ID, "label": j.Label, "sibling": young[0].ID,
		"sibling_age_s": math.Round(now - young[0].AdmittedAt), "wait_s": a.C.UnknownSiblingWaitS})
	return fmt.Sprintf(msg.T("同類工作（%s）第一次行緊，等佢量到用幾多先（最多 %s）", "a job of the same kind (%s) is running for the first time; waiting until its memory use is known (at most %s)"),
		j.Label, durText(a.C.UnknownSiblingWaitS))
}

func durText(s float64) string {
	if s >= 60 && math.Mod(s, 60) == 0 {
		return fmt.Sprintf(msg.T("%.0f 分鐘", "%.0f min"), s/60)
	}
	return fmt.Sprintf(msg.T("%.0f 秒", "%.0f s"), s)
}

// --- §16.3 C: backfill that keeps the head's start time ---------------------------------

// Plan is when the head of the queue is expected to start (spec-ramd-go §16.3 item 1).
type Plan struct {
	Known bool    // T could be worked out
	T     float64 // epoch seconds
	By    string  // the label of the running job whose end makes room
	Room  float64 // the head's room now (free − shared buffer − floor)
	// FreeAtT: room at T counting every reservation that ends by then; with
	// T unknown, the room once every running job has ended.
	FreeAtT float64
}

func (p Plan) etaField() any {
	if !p.Known {
		return "unknown"
	}
	return math.Round(p.T)
}

// freeRoom is how much j could take now and still leave FloorMB (and fit the
// slice): the same numbers TryAdmit uses (the shared buffer, spec-ramd-go
// §16.13). ok=false if memory cannot be read.
func (a *Admitter) freeRoom(j *state.Job) (float64, bool) {
	mi, err := a.jobMemory(j)
	if err != nil {
		return 0, false
	}
	return a.roomAfter(j, mi, a.S.RunningJobs(), nil), true
}

// roomAfter is j's room once the jobs in ended have ended: free memory grows
// by what they use now, and the shared buffer is taken over the jobs still
// running (spec-ramd-go §16.13; before it, every ended job gave back its whole
// reservation).
func (a *Admitter) roomAfter(j *state.Job, mi admissionMemory, running []*state.Job, ended map[string]bool) float64 {
	freed := 0.0
	var rest []*state.Job
	for _, r := range running {
		if ended[r.ID] {
			cur, _ := a.S.Cur(r)
			freed += cur
			continue
		}
		rest = append(rest, r)
	}
	buffer := 0.0
	if !(j.Daily && j.NeedMB <= a.C.DailyLaneMaxMB) {
		buffer = a.S.BufferMB(rest)
	}
	room := mi.afterFreeing(freed) - buffer - mi.floor
	if sr, ok := a.sliceRoom(); ok {
		room = math.Min(room, sr+freed-buffer)
	}
	return room
}

// ownEnd: when j is expected to end if it starts now (this command's longest
// recent run, else its label's: front-end QA S4), 0 = no record.
func (a *Admitter) ownEnd(j *state.Job, now float64) float64 {
	if secs := a.runSecs(j); secs > 0 {
		return math.Round(now + secs)
	}
	return 0
}

// runSecs: a job's expected run time, the whole command first, then the label
// (state.LongestSecs); logged once per job and source.
func (a *Admitter) runSecs(j *state.Job) float64 {
	secs, source := a.S.LongestSecs(j.Label, j.Variant)
	if source == "" {
		source = "none"
	}
	a.logOnce("runsecs:"+j.ID+":"+source, "run_secs", logx.F{"job": j.ID, "label": j.Label, "variant": j.Variant,
		"secs": secs, "source": source})
	return secs
}

// HeadPlan works out T: running jobs, in order of expected end (start + their
// label's longest of the last 20 runs; no record = never), end one by one
// until the head's room (roomAfter) covers its need. That end is T. Not
// covered = T unknown.
func (a *Admitter) HeadPlan(head *state.Job) Plan {
	now := a.now()
	mi, err := a.jobMemory(head)
	if err != nil {
		return Plan{}
	}
	running := a.S.RunningJobs()
	room := a.roomAfter(head, mi, running, nil)
	type rel struct {
		end   float64
		id    string
		label string
	}
	var known []rel
	all := map[string]bool{}
	for _, r := range running {
		all[r.ID] = true
		if secs := a.runSecs(r); secs > 0 {
			known = append(known, rel{end: math.Max(now, r.AdmittedAt+secs), id: r.ID, label: r.Label})
		}
	}
	p := Plan{Room: room, FreeAtT: a.roomAfter(head, mi, running, all)}
	if head.NeedMB <= room {
		p.Known, p.T, p.FreeAtT = true, now, room
		return p
	}
	sort.Slice(known, func(i, k int) bool { return known[i].end < known[k].end })
	ended := map[string]bool{}
	for i, r := range known {
		ended[r.id] = true
		if i+1 < len(known) && known[i+1].end <= r.end {
			continue // everything ending at the same moment comes back together
		}
		if got := a.roomAfter(head, mi, running, ended); got >= head.NeedMB {
			p.Known, p.T, p.By, p.FreeAtT = true, r.end, r.label, got
			return p
		}
	}
	return p
}

// backfillRule: may j (not the head) start before the head? (a) it ends
// before T, or (b) at T the head still fits beside it. T unknown: only (b),
// and only up to BackfillMaxMB. Copied from clearway src/scheduler.rs:933-975,
// agent-jobq jobq.py:773-834, coreslot PROTOCOL §10.3 (EASY backfill).
// Returns the rule ("a"/"b") or "" with the reason.
func (a *Admitter) backfillRule(j, head *state.Job, p Plan, now float64) (string, string) {
	if !p.Known && j.NeedMB > a.C.BackfillMaxMB {
		return "", a.sizeBlocker(j)
	}
	end := a.ownEnd(j, now)
	if p.Known && end > 0 && end <= p.T {
		return "a", ""
	}
	if p.FreeAtT-j.NeedMB >= head.NeedMB {
		return "b", ""
	}
	own := msg.T("冇時長紀錄", "no run-time record")
	if end > 0 {
		own = fmt.Sprintf(msg.T("預計 %s 完", "expected to end at %s"), clock(end))
	}
	headAt := msg.T("幾時開到未知", "start time unknown")
	if p.Known {
		headAt = fmt.Sprintf(msg.T("預計 %s 開到", "expected to start at %s"), clock(p.T))
	}
	return "", fmt.Sprintf(msg.T("插隊會拖慢隊頭（%s 要 %.0fMB，%s；呢個 job %s）", "skipping ahead would delay the head of the queue (%s needs %.0f MB, %s; this job: %s)"),
		head.Label, head.NeedMB, headAt, own)
}

// maxBackfill: the largest need with which j could start now as a backfill
// (0 = none): it must fit now, and either end before T or leave the head its
// room at T.
func (a *Admitter) maxBackfill(j, head *state.Job, p Plan, now, room float64) float64 {
	max := room
	if end := a.ownEnd(j, now); !(p.Known && end > 0 && end <= p.T) {
		max = math.Min(max, p.FreeAtT-head.NeedMB)
	}
	if !p.Known {
		max = math.Min(max, a.C.BackfillMaxMB)
	}
	return max
}

// --- §16.3 item 5: a head that cannot fit even with every ramroom job gone -------------

// infeasible is a head that cannot start even once every running ramroom job
// has ended: what blocks it is memory used by other programs.
type infeasible struct {
	Room    float64 // its room now (free − shared buffer − floor)
	AllRoom float64 // its room once every ramroom job has ended (free + their use now − floor)
}

// headInfeasible: need + floor > free + what every running ramroom job uses
// now (spec-ramd-go §16.3 item 5). Logged once per head as head_infeasible.
// A fast-lane head is judged on HardMB alone and never counts.
func (a *Admitter) headInfeasible(head *state.Job) (infeasible, bool) {
	if head == nil || a.IsFastLane(head) {
		return infeasible{}, false
	}
	mi, err := a.jobMemory(head)
	if err != nil {
		return infeasible{}, false
	}
	running := a.S.RunningJobs()
	sumCur := 0.0
	for _, r := range running {
		cur, _ := a.S.Cur(r)
		sumCur += cur
	}
	if head.NeedMB+mi.floor <= mi.afterFreeing(sumCur) {
		return infeasible{}, false
	}
	inf := infeasible{Room: a.roomAfter(head, mi, running, nil), AllRoom: mi.afterFreeing(sumCur) - mi.floor}
	a.logOnce("infeasible:"+head.ID, "head_infeasible", logx.F{"head": head.ID, "label": head.Label, "need_mb": head.NeedMB,
		"avail_mb": math.Round(mi.AvailMB), "running_cur_mb": math.Round(sumCur), "running_jobs": len(running),
		"floor_mb": mi.floor, "room_now_mb": math.Round(inf.Room), "room_all_ended_mb": math.Round(inf.AllRoom)})
	return inf, true
}

// text: "呢個工作要 6.0 GB，就算 ramroom 其他工作全部完咗都唔夠位（其他程式用緊）；
// 要等其他程式放位，或者縮到 3.8 GB（--mem 3.8G）". The size is what fits now,
// else what fits once ramroom's jobs end; none = no size.
func (inf infeasible) text(j *state.Job) string {
	out := fmt.Sprintf(msg.T("；呢個工作要 %.1f GB，就算 ramroom 其他工作全部完咗都唔夠位（其他程式用緊）；要等其他程式放位",
		"; this job needs %.1f GB and would not fit even if every other ramroom job ended (other programs are using the memory); it has to wait for other programs to free memory"), j.NeedMB/1024)
	fit := inf.Room
	if fit <= 0 {
		fit = inf.AllRoom
	}
	if size, flag, ok := sizeText(fit); ok && fit < j.NeedMB {
		out += fmt.Sprintf(msg.T("，或者縮到 %s（--mem %s）", ", or ask for %s or less (--mem %s)"), size, flag)
	}
	return out
}

// --- §16.4 D: when it is your turn, and how small would start now -----------------------

func clock(t float64) string { return time.Unix(int64(t), 0).Format("15:04") }

// headHints: for the waiting head, when it is expected to start and how
// small it would have to be to start now. Copied from clearway's wait message
// ("Unblocked when #1 ends, expected around 06:31. ... would pass now").
func (a *Admitter) headHints(j *state.Job) string {
	p := a.HeadPlan(j)
	out := ""
	if p.Known && p.By != "" {
		out += fmt.Sprintf(msg.T("；預計 %s 左右（等 %s 完）", "; expected around %s (when %s ends)"), clock(p.T), p.By)
	}
	return out + shrinkHint(p.Room, j.NeedMB)
}

// shrinkHint: "縮到 0.4 GB 或以下而家就入到（--mem 0.4G）", only when something
// smaller than the need would start now.
func shrinkHint(maxMB, need float64) string {
	if maxMB <= 0 || maxMB >= need {
		return ""
	}
	size, flag, _ := sizeText(maxMB)
	return fmt.Sprintf(msg.T("；縮到 %s 或以下而家就入到（--mem %s）", "; with %s or less it would start now (--mem %s)"), size, flag)
}

// sizeText: in GB with one decimal, rounded down, like the spec's example;
// under 0.1 GB in MB. ok=false for no room.
func sizeText(maxMB float64) (size, flag string, ok bool) {
	if maxMB < 1 {
		return "", "", false
	}
	size, flag = fmt.Sprintf("%.0f MB", math.Floor(maxMB)), fmt.Sprintf("%.0fM", math.Floor(maxMB))
	if g := math.Floor(maxMB/102.4) / 10; g >= 0.1 {
		size, flag = fmt.Sprintf("%.1f GB", g), fmt.Sprintf("%.1fG", g)
	}
	return size, flag, true
}

// Admitted records j as running (queue.Decider), before its client hears "go".
func (a *Admitter) Admitted(j *state.Job) error {
	j.Unit = UnitName(j)
	j.AdmittedAt = float64(a.S.Now().UnixNano()) / 1e9
	delete(a.logged, "sibling:"+j.ID)
	delete(a.logged, "starve:"+j.ID)
	delete(a.logged, "infeasible:"+j.ID)
	if j.Lane == "daily" {
		logx.Event("daily_lane", logx.F{"job": j.ID, "label": j.Label, "need_mb": j.NeedMB})
	}
	if err := a.S.RegisterRunning(j); err != nil {
		return err
	}
	if !a.IsFastLane(j) {
		a.lastStart = a.S.Now()
	}
	return nil
}
