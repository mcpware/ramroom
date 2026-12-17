// Package state is ramroom's shared state on disk (spec-ramd §3.4): queue
// tickets, the running-job registry, learned peaks, stop markers, results.
// The admission queue itself is not here: it lives in the daemon's memory
// (spec-ramd-go §13.2, package queue).
package state

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mcpware/ramroom/internal/config"
	"github.com/mcpware/ramroom/internal/logx"
	"github.com/mcpware/ramroom/internal/plat"
)

// Job is one `ramroom run` request, from queue to end. JSON keys match the
// Python ramd so a mixed fleet reads the same files during the switch-over.
type Job struct {
	ID             string   `json:"id"`
	Label          string   `json:"label"`
	Owner          string   `json:"owner"`
	OwnerSession   string   `json:"owner_session,omitempty"`
	NeedMB         float64  `json:"need_mb"`
	NeedKnown      bool     `json:"need_known"`
	NeedSource     string   `json:"need_source"`
	NeedRef        string   `json:"need_ref,omitempty"` // need_source "similar": the labels it was taken from (spec-ramd-go §16.1); "label_max": the label (§16.12)
	Variant        string   `json:"variant,omitempty"`  // normalized whole command (spec-ramd-go §16.12)
	Checkpoint     bool     `json:"checkpoint"`
	Restart        bool     `json:"restart"`
	Cmd            []string `json:"cmd"`
	Cwd            string   `json:"cwd"`
	ClientPID      int      `json:"client_pid"`
	ClientStart    uint64   `json:"client_start,omitempty"`
	Created        float64  `json:"created"`
	Daily          bool     `json:"daily"`
	Lane           string   `json:"lane,omitempty"`
	Unit           string   `json:"unit,omitempty"`
	AdmittedAt     float64  `json:"admitted_at,omitempty"`
	AdmitAvailMB   float64  `json:"admit_avail_mb,omitempty"`
	AdmitUnspentMB float64  `json:"admit_unspent_mb,omitempty"` // the old sum of unspent reservations, kept for the log
	AdmitBufferMB  float64  `json:"admit_buffer_mb,omitempty"`  // the shared buffer it was admitted with (spec-ramd-go §16.13)
	// Pooled: admitted on the shared buffer only (the old sum rule would have
	// refused it); stopped first within its tier (spec-ramd-go §16.13 item 2).
	Pooled   bool        `json:"pooled,omitempty"`
	Prio     int         `json:"prio"`
	QueuedAt float64     `json:"queued_at,omitempty"`
	Handle   plat.Handle `json:"handle"`
	Detached bool        `json:"detached,omitempty"`
	LogPath  string      `json:"log_path,omitempty"`

	ClientLimit *plat.CgroupLimit `json:"client_cgroup,omitempty"`
}

// Store reads and writes the state directory.
type Store struct {
	// ReadDir supplies the foreign registry, tickets and usage in a split shadow.
	// All mutating methods still use C.StateDir.
	ReadDir    string
	ReportedMB map[string]float64 // current usage from the foreign status snapshot

	C   *config.Config
	P   plat.Platform
	Now func() time.Time
	// Usage, when set, answers recent-usage questions from the live daemon's
	// memory (spec-ramd-go §13.2); otherwise usage/<id>.json is read (a shadow
	// daemon reading the Python ramd's files, and tests).
	Usage func(id string) (*UsageRecord, bool)
	// Manual, when set, gives a reservation a person set by hand (spec-ramd-go
	// §14.2); the reservation is then min(that, the automatic one).
	Manual func(id string) (float64, bool)
}

// New returns a Store with the real clock.
func New(c *config.Config, p plat.Platform) *Store { return &Store{C: c, P: p, Now: time.Now} }

func (s *Store) now() float64 { return float64(s.Now().UnixNano()) / 1e9 }

// busyRetries/busyWait: on Windows a file another process has open cannot be
// replaced or, while being replaced, opened (Go opens files without
// FILE_SHARE_DELETE, syscall_windows.go), so a rename or read that collides
// with the daemon's once-a-second reads fails for a moment. Found 11-28 by
// E15 on the Windows test machine: ~1,900 *.tmp files left after 1,000 jobs. Retry briefly.
const (
	busyRetries = 50
	busyWait    = 10 * time.Millisecond
)

// WriteJSON writes atomically (tmp + rename). It never leaves the tmp file
// behind (spec-ramd-go §13.5).
func WriteJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return WriteFileAtomic(path, b)
}

// WriteFileAtomic writes b to path through a tmp file and a rename, retrying
// a rename that collides with a reader on Windows; the tmp file never stays.
func WriteFileAtomic(path string, b []byte) error {
	var err error
	tmp := path + ".tmp" + strconv.Itoa(os.Getpid())
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		os.Remove(tmp)
		return err
	}
	for i := 0; ; i++ {
		err = os.Rename(tmp, path)
		if err == nil || errors.Is(err, os.ErrNotExist) || i >= busyRetries {
			break
		}
		time.Sleep(busyWait)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// ReadJSON reads path into v; false if missing or broken.
func ReadJSON(path string, v any) bool {
	var b []byte
	var err error
	for i := 0; ; i++ {
		b, err = os.ReadFile(path)
		if err == nil || errors.Is(err, os.ErrNotExist) || i >= busyRetries {
			break
		}
		time.Sleep(busyWait)
	}
	if err != nil {
		return false
	}
	return json.Unmarshal(b, v) == nil
}

// TryLock takes path without waiting; ok=false if someone holds it.
func (s *Store) TryLock(path string) (release func(), ok bool, err error) {
	rel, err := s.lockPath(path, true)
	if err != nil {
		return nil, false, nil
	}
	return rel, true, nil
}

func (s *Store) lockPath(path string, nonblock bool) (func(), error) {
	if err := s.C.EnsureDirs(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f, nonblock); err != nil {
		f.Close()
		return nil, err
	}
	return func() { unlockFile(f); f.Close() }, nil
}

// clientAlive: the job's `ramroom run` supervisor is still there (pid reuse checked).
func (s *Store) clientAlive(pid int, start uint64) bool {
	if pid <= 0 {
		return false
	}
	return s.P.ProcAlive(pid, start)
}

// --- queue tickets (legacy) ---------------------------------------------------------------
// The queue now lives in the daemon (spec-ramd-go §13.2). These read and
// write the Python ramd's ticket files, which only a shadow daemon still
// reads (§9.3, §13.6).
// Ticket names sort into admission order: priority class, then arrival.
// spec-ramd §3.4/4d: 0 restart, 1 human, 2 daily work, 3 other agents/services.

// AddTicket queues j with prio and returns the ticket path.
func (s *Store) AddTicket(j *Job, prio int) (string, error) {
	if err := s.C.EnsureDirs(); err != nil {
		return "", err
	}
	j.Prio = prio
	j.QueuedAt = s.now()
	name := fmt.Sprintf("%d-%020d-%s.json", prio, s.Now().UnixNano(), j.ID)
	p := filepath.Join(s.C.QueueDir(), name)
	return p, WriteJSON(p, j)
}

func (s *Store) inputDir(ownDir string) string {
	if s.ReadDir != "" {
		return filepath.Join(s.ReadDir, filepath.Base(ownDir))
	}
	return ownDir
}

// inputFiles lists registry rows in filename order (also the ticket priority order).
func (s *Store) inputFiles(ownDir string) []string {
	dir := s.inputDir(ownDir)
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		if !e.IsDir() && filepath.Ext(e.Name()) == ".json" {
			names = append(names, filepath.Join(dir, e.Name()))
		}
	}
	return names
}

// Tickets lists live tickets in admission order; tickets of dead clients are removed.
func (s *Store) Tickets() []string {
	var out []string
	for _, p := range s.inputFiles(s.C.QueueDir()) {
		var t Job
		if !ReadJSON(p, &t) || !s.clientAlive(t.ClientPID, t.ClientStart) {
			if s.ReadDir == "" {
				os.Remove(p)
			}
			continue
		}
		out = append(out, p)
	}
	return out
}

// ReadTicket reads one ticket.
func ReadTicket(p string) (*Job, bool) {
	var t Job
	if !ReadJSON(p, &t) {
		return nil, false
	}
	return &t, true
}

// TicketPrio is the priority encoded in a ticket name.
func TicketPrio(p string) (int, bool) {
	n, err := strconv.Atoi(strings.SplitN(filepath.Base(p), "-", 2)[0])
	return n, err == nil
}

// --- running registry ----------------------------------------------------------------------

func (s *Store) runPath(id string) string { return filepath.Join(s.C.RunningDir(), id+".json") }

// RegisterRunning records an admitted job.
func (s *Store) RegisterRunning(j *Job) error { return WriteJSON(s.runPath(j.ID), j) }

// UnregisterRunning removes it.
func (s *Store) UnregisterRunning(id string) { os.Remove(s.runPath(id)) }

// JobUnitPrefix recognizes Go job units and, when reading ramd state, Python units.
func (s *Store) JobUnitPrefix(unit string) bool {
	dir := s.ReadDir
	if dir == "" {
		dir = s.C.StateDir
	}
	if strings.HasPrefix(unit, "ramroom-") {
		return true
	}
	if !strings.HasPrefix(unit, "ramd-") {
		return false
	}
	if filepath.Base(filepath.Clean(dir)) == "ramd" {
		return true
	}
	_, err := os.Stat(filepath.Join(dir, "ramd.log"))
	return err == nil
}

func (s *Store) StrayUnits(jobs []*Job, units []plat.SliceUnit) []plat.SliceUnit {
	registered := map[string]bool{}
	for _, j := range jobs {
		registered[j.Unit] = true
		registered[j.Handle.Unit] = true
	}
	var strays []plat.SliceUnit
	for _, u := range units {
		if s.JobUnitPrefix(u.Unit) && !registered[u.Unit] {
			strays = append(strays, u)
		}
	}
	return strays
}

// RunningJobs lists admitted jobs whose supervisor is alive. A dead
// supervisor's entry is kept when its job is still alive (the daemon
// force-stops such orphans, spec-ramd-go §2.3) and dropped otherwise.
func (s *Store) RunningJobs() []*Job {
	var out []*Job
	for _, p := range s.inputFiles(s.C.RunningDir()) {
		var j Job
		if !ReadJSON(p, &j) {
			continue
		}
		if j.Handle.Mode == "" && j.Unit != "" && s.P.Name() == "linux-systemd" {
			// admitted but not started yet, or written by the Python ramd (which
			// has no handle): its scope, if any, is the unit it was given
			j.Handle = plat.Handle{Mode: "systemd", Unit: j.Unit}
		}
		if !s.clientAlive(j.ClientPID, j.ClientStart) && (j.Handle.Mode == "" || !s.P.Alive(j.Handle)) {
			if s.ReadDir == "" {
				os.Remove(p)
			}
			continue
		}
		out = append(out, &j)
	}
	return out
}

// SupervisorAlive tells the daemon whether a job still has its `ramroom run`.
func (s *Store) SupervisorAlive(j *Job) bool { return s.clientAlive(j.ClientPID, j.ClientStart) }

// --- recent usage (daemon -> admission, spec-ramd §3.5c) -----------------------------------

// UsageRecord is usage/<id>.json.
type UsageRecord struct {
	T        float64      `json:"t"`
	Since    float64      `json:"since"`
	Samples  [][2]float64 `json:"samples"` // [time, MB]
	Lifetime float64      `json:"lifetime_mb"`
}

func (s *Store) usagePath(id string) string { return filepath.Join(s.C.UsageDir(), id+".json") }

// WriteUsage / RemoveUsage are the daemon's side.
func (s *Store) WriteUsage(id string, r *UsageRecord) error { return WriteJSON(s.usagePath(id), r) }
func (s *Store) RemoveUsage(id string)                      { os.Remove(s.usagePath(id)) }

func (s *Store) usageRecord(id string) (*UsageRecord, bool) {
	if s.Usage != nil {
		return s.Usage(id)
	}
	var rec UsageRecord
	if !ReadJSON(filepath.Join(s.inputDir(s.C.UsageDir()), id+".json"), &rec) {
		return nil, false
	}
	return &rec, true
}

// UsageIDs lists ids with a usage record.
func (s *Store) UsageIDs() []string {
	m, _ := filepath.Glob(filepath.Join(s.C.UsageDir(), "*.json"))
	out := make([]string, 0, len(m))
	for _, p := range m {
		out = append(out, strings.TrimSuffix(filepath.Base(p), ".json"))
	}
	return out
}

// MeasuredUsage reads the scope on the live daemon. A split shadow gets
// current MB from status.json and observed peaks from the usage buckets.
func (s *Store) MeasuredUsage(j *Job) plat.Usage {
	if s.ReadDir == "" {
		return s.P.Usage(j.Handle)
	}
	cur, ok := s.ReportedMB[j.ID]
	u := plat.Usage{CurMB: cur, PeakMB: cur, OK: ok}
	if rec, found := s.usageRecord(j.ID); found {
		u.PeakMB = math.Max(u.PeakMB, rec.Lifetime)
		for _, sample := range rec.Samples {
			u.PeakMB = math.Max(u.PeakMB, sample[1])
		}
	}
	return u
}

// Cur returns a job's current usage and its lifetime peak as best known.
func (s *Store) Cur(j *Job) (cur, lifetime float64) {
	u := s.MeasuredUsage(j)
	cur, lifetime = u.CurMB, math.Max(u.PeakMB, u.CurMB)
	if s.ReadDir == "" {
		if rec, ok := s.usageRecord(j.ID); ok {
			lifetime = math.Max(lifetime, rec.Lifetime)
		}
	}
	return cur, lifetime
}

// RecentPeakMB: spec-ramd §3.5c. Highest usage over the last PeakWindow from
// the daemon's record, never below current usage. Falls back to the lifetime
// peak when the record is missing, stale, or does not cover the whole window
// (reserving too much is the safe side).
func (s *Store) RecentPeakMB(j *Job) float64 {
	cur, lifetime := s.Cur(j)
	now := s.now()
	rec, ok := s.usageRecord(j.ID)
	if !ok || now-rec.T > s.C.UsageStale.Seconds() {
		return lifetime
	}
	start := math.Max(j.AdmittedAt, now-s.C.PeakWindow.Seconds())
	if rec.Since > start+s.C.UsageStale.Seconds() {
		return lifetime
	}
	m := cur
	for _, smp := range rec.Samples {
		if smp[0] >= now-s.C.PeakWindow.Seconds() && smp[1] > m {
			m = smp[1]
		}
	}
	return m
}

func (s *Store) judged(j *Job) bool {
	adm := j.AdmittedAt
	if adm == 0 {
		adm = s.now()
	}
	return s.now()-adm >= s.C.DecayAfter.Seconds()
}

// ReservedMB: spec-ramd §3.5c. Young: its need. Judged: min(need, max(DecayFactor ×
// recent peak, DecayMinMB)) (Borg 2015 §5.5: reservations decay towards actual
// usage plus a margin).
func (s *Store) ReservedMB(j *Job) float64 {
	need := s.AutoReservedMB(j)
	if s.Manual != nil {
		if m, ok := s.Manual(j.ID); ok {
			need = math.Min(need, m)
		}
	}
	return need
}

// AutoReservedMB is the reservation without a person's adjustment.
func (s *Store) AutoReservedMB(j *Job) float64 {
	need := j.NeedMB
	if s.judged(j) {
		need = math.Min(need, s.DecayTargetMB(j))
	}
	return need
}

// DecayTargetMB: what the reservation shrinks to once the job is judged.
func (s *Store) DecayTargetMB(j *Job) float64 {
	return math.Max(s.C.DecayFactor*s.RecentPeakMB(j), s.C.DecayMinMB)
}

// During launch several clients can see the same free RAM before their
// processes allocate it. Charge each outstanding request during this window,
// including resumable jobs. Never release an unobserved start on time alone.
func (s *Store) launching(j *Job, u plat.Usage) bool {
	return j.AdmittedAt > 0 && (s.now()-j.AdmittedAt < 30 || !u.OK || u.CurMB <= 0)
}

// admissionMB discounts overestimates for scheduling only. Keep the original
// reservation for runaway detection and emergency ordering. Require a minute
// of continuous, fresh, nearly level bucket peaks before easing the charge
// down over the next minute. A new rise removes the discount immediately.
func (s *Store) admissionMB(j *Job, u plat.Usage, need float64) float64 {
	now := s.now()
	if !u.OK || u.CurMB <= 0 || j.AdmittedAt <= 0 || now-j.AdmittedAt <= 60 || s.judged(j) {
		return need
	}
	rec, ok := s.usageRecord(j.ID)
	if !ok || len(rec.Samples) < 7 {
		return need
	}
	last := rec.Samples[len(rec.Samples)-1][0]
	if last > now || now-last > 15 {
		return need
	}
	low, high, oldest := u.CurMB, u.CurMB, last
	count := 0
	for i := len(rec.Samples) - 1; i >= 0; i-- {
		ts, v := rec.Samples[i][0], rec.Samples[i][1]
		if ts < j.AdmittedAt || ts > oldest || oldest-ts > 15 || v <= 0 {
			break
		}
		if math.Max(high, v)-math.Min(low, v) >= trendRiseMB {
			break
		}
		low, high = math.Min(low, v), math.Max(high, v)
		oldest = ts
		count++
		if last-oldest >= 120 {
			break
		}
	}
	if count < 7 || last-oldest <= 60 {
		return need
	}
	peak := math.Max(rec.Lifetime, math.Max(u.PeakMB, high))
	target := math.Max(s.C.DecayMinMB, peak*s.C.DecayFactor)
	return need - math.Max(0, need-target)*math.Min(1, (last-oldest-60)/60)
}

// Charges returns the conservative sum, admission buffer and largest
// established contributor from a single pass over the running jobs.
func (s *Store) Charges(jobs []*Job) (sum, buffer float64, holder string) {
	shared := 0.0
	for _, j := range jobs {
		u := s.MeasuredUsage(j)
		launch := s.launching(j, u)
		if !launch && s.C.ReleaseRestartable && j.Checkpoint && j.Restart {
			continue
		}
		cur := u.CurMB
		if !u.OK {
			cur = 0
		}
		need := s.ReservedMB(j)
		raw := math.Max(0, need-cur)
		sum += raw
		if launch {
			buffer += raw
			continue
		}
		charge := math.Max(0, s.admissionMB(j, u, need)-cur)
		if charge > shared {
			shared, holder = charge, j.ID
		}
	}
	return sum, buffer + shared, holder
}

func (s *Store) UnspentMB(jobs []*Job) float64   { total, _, _ := s.Charges(jobs); return total }
func (s *Store) BufferMB(jobs []*Job) float64    { _, b, _ := s.Charges(jobs); return b }
func (s *Store) BufferHolder(jobs []*Job) string { _, _, id := s.Charges(jobs); return id }

// TrendWindow: how far back "flat or rising" looks (spec-ramd-go §16.13 item 3).
const TrendWindow = 180.0

// trendRiseMB: growth over TrendWindow above which a job counts as rising
// (judgment: well above sampling noise, small next to the 0.5 GB the wait
// table treats as a material change).
const trendRiseMB = 100.0

// Trend is "rising" when the job uses at least trendRiseMB more now than the
// lowest it used over the last TrendWindow seconds, else "flat". A job with
// no usage record yet is "rising" (it has just started; lowering it is not safe).
func (s *Store) Trend(j *Job) string {
	cur, _ := s.Cur(j)
	rec, ok := s.usageRecord(j.ID)
	if !ok || len(rec.Samples) == 0 {
		return "rising"
	}
	now := s.now()
	low := math.Inf(1)
	for _, smp := range rec.Samples {
		if smp[0] >= now-TrendWindow {
			low = math.Min(low, smp[1])
		}
	}
	if math.IsInf(low, 1) {
		low = rec.Samples[len(rec.Samples)-1][1]
	}
	if cur-low >= trendRiseMB {
		return "rising"
	}
	return "flat"
}

// OverReservedMB: reservation − highest use in the last 10 minutes (spec-ramd-go
// §16.13 item 3). Negative when the job uses more than it reserves.
func (s *Store) OverReservedMB(j *Job) float64 {
	return s.ReservedMB(j) - s.RecentPeakMB(j)
}

// --- markers: stopped (daemon -> supervisor), results, ctl ---------------------------------

// Stopped is stopped/<id>.json.
type Stopped struct {
	T      float64 `json:"t"`
	Reason string  `json:"reason"`
}

func (s *Store) MarkStopped(id, reason string) error {
	return WriteJSON(filepath.Join(s.C.StoppedDir(), id+".json"), Stopped{T: s.now(), Reason: reason})
}

// PeekStopped reads the marker without removing it.
func (s *Store) PeekStopped(id string) (*Stopped, bool) {
	var st Stopped
	ok := ReadJSON(filepath.Join(s.C.StoppedDir(), id+".json"), &st)
	return &st, ok
}

func (s *Store) PopStopped(id string) (*Stopped, bool) {
	p := filepath.Join(s.C.StoppedDir(), id+".json")
	var st Stopped
	ok := ReadJSON(p, &st)
	os.Remove(p)
	return &st, ok
}

// Ctl is ctl/<id>.json: a request from the daemon or a session to the job's
// supervisor (spec-ramd-go §2.3).
type Ctl struct {
	Action string  `json:"action"` // "stop"
	Reason string  `json:"reason"`
	T      float64 `json:"t"`
}

func (s *Store) ctlPath(id string) string { return filepath.Join(s.C.CtlDir(), id+".json") }

func (s *Store) WriteCtl(id string, c Ctl) error {
	c.T = s.now()
	return WriteJSON(s.ctlPath(id), c)
}

func (s *Store) PopCtl(id string) (*Ctl, bool) {
	var c Ctl
	ok := ReadJSON(s.ctlPath(id), &c)
	if ok {
		os.Remove(s.ctlPath(id))
	}
	return &c, ok
}

// Result is what `ramroom _exec` (inside a systemd scope) leaves for its supervisor.
type Result struct {
	Invocation string   `json:"invocation,omitempty"`
	Pending    bool     `json:"pending,omitempty"`
	RC         int      `json:"rc"`
	PeakMB     *float64 `json:"peak_mb"`
	OOMKills   int      `json:"oom_kills"`
	Secs       float64  `json:"secs"`
	Error      string   `json:"error,omitempty"`
}

func (s *Store) WriteResult(id string, r Result) error {
	return WriteJSON(filepath.Join(s.C.ResultDir(), id+".json"), r)
}

func (s *Store) PopResult(id string) (*Result, bool) {
	p := filepath.Join(s.C.ResultDir(), id+".json")
	var r Result
	ok := ReadJSON(p, &r)
	os.Remove(p)
	return &r, ok
}

// --- learned usage (spec-ramd-go §13.3) ---------------------------------------------------
// One small table instead of an ever-growing history: per kind of job (label)
// only the last HistoryN peaks and run times, which is all admission (§3.4)
// and the long-job note (§3 item 6) ever read. The old history.jsonl is read
// once to build the table and is never written or deleted.

// HistoryRec is one finished run (same keys as the Python ramd's history.jsonl).
type HistoryRec struct {
	PeakMeasured   bool    `json:"-"` // distinguishes a measured zero from a missing legacy peak
	T              float64 `json:"t"`
	Label          string  `json:"label"`
	Owner          string  `json:"owner"`
	NeedMB         float64 `json:"need_mb"`
	PeakMB         float64 `json:"peak_mb"`
	PeakLowerBound bool    `json:"peak_lower_bound"`
	Secs           float64 `json:"secs"`
	RC             int     `json:"rc"`
	OOMKill        bool    `json:"oom_kill"`
	StoppedByRamd  bool    `json:"stopped_by_ramd"`
	Attempt        int     `json:"attempt"`
	Platform       string  `json:"platform,omitempty"`
	// Variant: the whole command, normalized (spec-ramd-go §16.12); "" = not known.
	Variant string `json:"variant,omitempty"`
}

// LabelStat is one row of learned.json.
type LabelStat struct {
	Peaks     []float64 `json:"peaks"`      // last HistoryN non-zero peaks (MB)
	Secs      []float64 `json:"secs"`       // last HistoryN run times
	T         float64   `json:"t"`          // last run ended
	LastPeak  float64   `json:"last_peak"`  // `ramroom estimate` reads its probe's run
	LastLower bool      `json:"last_lower"` // last peak is only a lower bound
	// Variants: the same label run with different arguments, keyed by the
	// normalized whole command (spec-ramd-go §16.12). Absent in tables written
	// before §16.12; those still load and the label layer is used.
	Variants map[string]*VariantStat `json:"variants,omitempty"`
	// NoteDay: the day (YYYY-MM-DD, local) the --checkpoint reminder was last
	// printed for this label; once a day (front-end QA N1).
	NoteDay string `json:"note_day,omitempty"`
}

// VariantStat is one whole command under a label (spec-ramd-go §16.12).
type VariantStat struct {
	Peaks []float64 `json:"peaks"` // last HistoryN non-zero peaks (MB)
	Secs  []float64 `json:"secs"`  // last HistoryN run times
	T     float64   `json:"t"`     // last run ended
}

// Learned is learned.json: label -> stats.
type Learned map[string]*LabelStat

func lastN(xs []float64, n int) []float64 {
	if len(xs) > n {
		return append([]float64(nil), xs[len(xs)-n:]...)
	}
	return xs
}

func (l Learned) add(r HistoryRec, n, maxLabels, maxVariants int) {
	st := l[r.Label]
	if st == nil {
		st = &LabelStat{}
		l[r.Label] = st
	}
	if r.PeakMB > 0 || r.PeakMeasured {
		st.Peaks = lastN(append(st.Peaks, r.PeakMB), n)
	}
	st.Secs = lastN(append(st.Secs, r.Secs), n)
	st.T, st.LastPeak, st.LastLower = r.T, r.PeakMB, r.PeakLowerBound
	if r.Variant != "" {
		st.addVariant(r, n, maxVariants)
	}
	for len(l) > maxLabels { // drop the kind of job unused the longest
		oldest, ot := "", math.Inf(1)
		for k, v := range l {
			if v.T < ot {
				oldest, ot = k, v.T
			}
		}
		delete(l, oldest)
	}
}

func (st *LabelStat) addVariant(r HistoryRec, n, maxVariants int) {
	if st.Variants == nil {
		st.Variants = map[string]*VariantStat{}
	}
	v := st.Variants[r.Variant]
	if v == nil {
		v = &VariantStat{}
		st.Variants[r.Variant] = v
	}
	if r.PeakMB > 0 || r.PeakMeasured {
		v.Peaks = lastN(append(v.Peaks, r.PeakMB), n)
	}
	v.Secs = lastN(append(v.Secs, r.Secs), n)
	v.T = r.T
	for maxVariants > 0 && len(st.Variants) > maxVariants { // drop the variant unused the longest (judgment)
		oldest, ot := "", math.Inf(1)
		for k, x := range st.Variants {
			if x.T < ot {
				oldest, ot = k, x.T
			}
		}
		delete(st.Variants, oldest)
	}
}

// loadLearned reads learned.json; the first time, it builds it from the old
// history.jsonl (same peaks and times LabelPeaks/LabelLongestSecs used to read).
func (s *Store) loadLearned() Learned {
	l := Learned{}
	if ReadJSON(s.C.LearnedFile(), &l) {
		return l
	}
	hist := s.History()
	for _, r := range hist {
		l.add(r, s.C.HistoryN, s.C.LearnedMaxLabels, s.C.LearnedMaxVariants)
	}
	if len(hist) > 0 { // build once, not on every read
		WriteJSON(s.C.LearnedFile(), l)
	}
	return l
}

// RecordRun adds a finished run to learned.json. Several `ramroom run` can end
// at once, so the read-modify-write happens under learned.lock.
func (s *Store) RecordRun(r HistoryRec) error {
	if err := s.C.EnsureDirs(); err != nil {
		return err
	}
	rel, err := s.lockPath(s.C.LearnedFile()+".lock", false)
	if err != nil {
		return err
	}
	defer rel()
	l := s.loadLearned()
	l.add(r, s.C.HistoryN, s.C.LearnedMaxLabels, s.C.LearnedMaxVariants)
	r.Variant = ""
	rows := append([]HistoryRec{r}, s.RecentExits()...)
	if err := WriteJSON(filepath.Join(s.C.StateDir, "recent-exits.json"), rows[:min(20, len(rows))]); err != nil {
		logx.Event("error", logx.F{"where": "recent_exits", "error": err.Error()})
	}
	return WriteJSON(s.C.LearnedFile(), l)
}

// TakeNoteDay: true (and day recorded) if the --checkpoint reminder was not
// printed yet today for label. A label never run gets a row with only the day.
// On any error it says true: a reminder too many is harmless.
func (s *Store) TakeNoteDay(label, day string) bool {
	if err := s.C.EnsureDirs(); err != nil {
		return true
	}
	rel, err := s.lockPath(s.C.LearnedFile()+".lock", false)
	if err != nil {
		return true
	}
	defer rel()
	l := s.loadLearned()
	st := l[label]
	if st != nil && st.NoteDay == day {
		return false
	}
	if st == nil {
		st = &LabelStat{}
		l[label] = st
	}
	st.NoteDay = day
	WriteJSON(s.C.LearnedFile(), l)
	return true
}

// LearnedAll returns the whole learned table (spec-ramd-go §16.1 looks for
// similar labels in it).
func (s *Store) LearnedAll() Learned { return s.loadLearned() }

// LabelStat returns label's row (nil if never seen).
func (s *Store) LabelStat(label string) *LabelStat { return s.loadLearned()[label] }

// History reads the old history.jsonl (bad lines skipped). Only used to build
// learned.json the first time.
func (s *Store) History() []HistoryRec {
	f, err := os.Open(s.C.HistoryFile())
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []HistoryRec
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		var r HistoryRec
		if json.Unmarshal(sc.Bytes(), &r) == nil {
			out = append(out, r)
		}
	}
	return out
}

// LabelLongestSecs: the longest of label's last HistoryN runs, 0 if never seen
// (spec-ramd-go §3 item 6).
func (s *Store) LabelLongestSecs(label string) float64 {
	longest := 0.0
	if st := s.LabelStat(label); st != nil {
		for _, x := range st.Secs {
			longest = math.Max(longest, x)
		}
	}
	return longest
}

// LongestSecs is the run-time lookup backfill uses (spec-ramd-go §16.3),
// falling back the way the memory estimate does (§16.12; front-end QA S4):
// this whole command's longest recent run, else the label's. 0 = no record.
// Different labels are never merged.
func (s *Store) LongestSecs(label, variant string) (secs float64, source string) {
	st := s.LabelStat(label)
	if st == nil {
		return 0, ""
	}
	if v := st.Variants[variant]; variant != "" && v != nil && len(v.Secs) > 0 {
		for _, x := range v.Secs {
			secs = math.Max(secs, x)
		}
		if secs > 0 {
			return secs, "variant"
		}
	}
	for _, x := range st.Secs {
		secs = math.Max(secs, x)
	}
	if secs > 0 {
		return secs, "label"
	}
	return 0, ""
}

// LabelPeaks: the last HistoryN non-zero peaks of label (coreslot).
func (s *Store) LabelPeaks(label string) []float64 {
	if st := s.LabelStat(label); st != nil {
		return st.Peaks
	}
	return nil
}

// Percentile is nearest-rank (same as the Python ramd).
func Percentile(vals []float64, pct float64) float64 {
	s := append([]float64(nil), vals...)
	sort.Float64s(s)
	k := int(math.Ceil(pct/100*float64(len(s)))) - 1
	if k < 0 {
		k = 0
	}
	return s[k]
}

// LearnedNeedMB is p90 of the label's recent peaks; ok=false if never seen.
func (s *Store) LearnedNeedMB(label string) (float64, bool) {
	p := s.LabelPeaks(label)
	if len(p) == 0 {
		return 0, false
	}
	return Percentile(p, s.C.PeakPctl), true
}

// VariantNeedMB is p90 of this whole command's recent peaks (spec-ramd-go
// §16.12 step 1); ok=false if this command never ran with a peak.
func (s *Store) VariantNeedMB(label, variant string) (float64, bool) {
	peaks := s.VariantPeaks(label, variant)
	if len(peaks) == 0 {
		return 0, false
	}
	return Percentile(peaks, s.C.PeakPctl), true
}

func (s *Store) VariantPeaks(label, variant string) []float64 {
	if variant == "" {
		return nil
	}
	st := s.LabelStat(label)
	if st == nil || st.Variants[variant] == nil {
		return nil
	}
	return st.Variants[variant].Peaks
}

// LabelMaxMB is the highest peak among every record the label keeps, its own
// last peaks and every variant's (spec-ramd-go §16.12 step 2: arguments never
// seen may need more than all before, so not p90); ok=false if none.
func (s *Store) LabelMaxMB(label string) (float64, bool) {
	st := s.LabelStat(label)
	if st == nil {
		return 0, false
	}
	m, ok := 0.0, false
	for _, p := range st.Peaks {
		m, ok = math.Max(m, p), true
	}
	for _, v := range st.Variants {
		for _, p := range v.Peaks {
			m, ok = math.Max(m, p), true
		}
	}
	return m, ok
}

// --- daemon state ---------------------------------------------------------------------------

// DaemonState is daemon.json.
type DaemonState struct {
	T         float64 `json:"t"`
	Emergency bool    `json:"emergency"`
	AvailMB   float64 `json:"available_mb"`
	Pressure  float64 `json:"pressure"`
	Streak    int     `json:"streak"`
	PID       int     `json:"pid"`
	Platform  string  `json:"platform"`
	Shadow    bool    `json:"shadow,omitempty"`
}

// Daemon reads daemon.json; fresh=false if missing or older than DaemonStale.
func (s *Store) Daemon() (DaemonState, bool) {
	var d DaemonState
	if !ReadJSON(s.C.DaemonFile(), &d) {
		return d, false
	}
	return d, s.now()-d.T <= s.C.DaemonStale.Seconds()
}

// Emergency: the daemon is fresh and stopping things (a dead daemon must never block jobs).
func (s *Store) Emergency() bool {
	d, fresh := s.Daemon()
	return fresh && d.Emergency && !d.Shadow
}

// CleanStale removes what nobody will read again (spec-ramd-go §13.5):
// half-written *.tmp* files older than StaleTmp (a writer killed between write
// and rename; 35 such empty files were found on the laptop on 11-28),
// background-job logs older than JobLogKeep, and keeps only the last
// KilledKeep lines of killed_sessions.jsonl. Returns how many files it removed.
func (s *Store) CleanStale() int {
	n := 0
	tmpCut := s.Now().Add(-s.C.StaleTmp)
	filepath.WalkDir(s.C.StateDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.Contains(d.Name(), ".tmp") {
			return nil
		}
		if fi, err := d.Info(); err == nil && fi.ModTime().Before(tmpCut) && os.Remove(p) == nil {
			n++
		}
		return nil
	})
	logCut := s.Now().Add(-s.C.JobLogKeep)
	m, _ := filepath.Glob(filepath.Join(s.C.JobLogDir(), "*.log"))
	h, _ := filepath.Glob(filepath.Join(s.C.JobLogDir(), "*.handoff.json")) // a --detach that gave up waiting
	m = append(m, h...)
	for _, p := range m {
		if fi, err := os.Stat(p); err == nil && fi.ModTime().Before(logCut) && os.Remove(p) == nil {
			n++
		}
	}
	if s.C.KilledKeep > 0 {
		KeepLastLines(s.C.KilledFile(), s.C.KilledKeep)
	}
	return n
}

// KeepLastLines rewrites file with only its last n lines (no-op if shorter).
func KeepLastLines(file string, n int) error {
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	lines := strings.SplitAfter(string(b), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) <= n {
		return nil
	}
	return WriteFileAtomic(file, []byte(strings.Join(lines[len(lines)-n:], "")))
}

// Cleanup removes marker files older than a day.
func (s *Store) Cleanup() {
	cut := s.Now().Add(-24 * time.Hour)
	for _, d := range []string{s.C.StoppedDir(), s.C.ResultDir(), s.C.CtlDir()} {
		m, _ := filepath.Glob(filepath.Join(d, "*.json"))
		for _, p := range m {
			if fi, err := os.Stat(p); err == nil && fi.ModTime().Before(cut) {
				os.Remove(p)
			}
		}
	}
}

// ErrNotConfigured: spec-ramd-go §6.1.
var ErrNotConfigured = errors.New("ramroom is not set up yet")

// RecentExits is a bounded, command-free board history, newest first.
func (s *Store) RecentExits() []HistoryRec {
	var rows []HistoryRec
	ReadJSON(filepath.Join(s.C.StateDir, "recent-exits.json"), &rows)
	return rows[:min(20, len(rows))]
}
