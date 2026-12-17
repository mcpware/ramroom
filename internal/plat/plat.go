// Package plat is the only place that talks to the operating system
// (spec-ramd-go §2). Everything above it is the same on Linux, macOS and Windows.
package plat

import (
	"errors"
	"io"
	"time"
)

// ErrUnsupported: the platform cannot do this (e.g. freezing on Windows, spec-ramd-go §2.4).
var ErrUnsupported = errors.New("not supported on this platform")

// MemInfo is the whole machine (spec-ramd-go §2.1).
type MemInfo struct {
	HostAvailableMB float64 // before a local jobs slice constrains admissions
	TotalMB         float64
	AvailMB         float64
	SwapFreeMB      float64
	// Pressure: the platform's "machine is struggling" signal, 0-100, higher is worse.
	// Linux PSI some avg10; macOS compressor occupancy %; Windows commit %.
	Pressure     float64
	PressureName string
	// LimitMB: the workload cgroup limit, when smaller than
	// the machine (Linux, spec-ramd-go §16.11); 0 = none. AvailMB already counts it.
	LimitMB     float64
	ClientLimit *CgroupLimit // run sends its inherited cgroup budget with the join
}

// FloorBaseMB is the "total memory" the floor ratio is taken from (spec-ramd-go
// §2.1): the cgroup limit when there is one (§16.11), else the machine's RAM.
func (m MemInfo) FloorBaseMB() float64 {
	if m.LimitMB > 0 && (m.TotalMB <= 0 || m.LimitMB < m.TotalMB) {
		return m.LimitMB
	}
	return m.TotalMB
}

// Limited: ramroom runs inside a cgroup whose limit is smaller than the
// machine (spec-ramd-go §16.11), so FloorBaseMB is that limit.
func (m MemInfo) Limited() bool {
	return m.LimitMB > 0 && (m.TotalMB <= 0 || m.LimitMB < m.TotalMB)
}

// Proc is one process as the process table shows it.
type Proc struct {
	PID    int
	PPID   int
	PGID   int
	Start  uint64 // opaque start-time token; equal (pid, Start) = same process
	Name   string // executable basename
	Args   []string
	RSSMB  float64
	Zombie bool // process has exited and only its table entry remains (Linux state Z or X)
}

// Handle identifies a running job well enough for any ramroom process (the
// supervisor or the daemon) to measure and stop it. It is stored as JSON in
// the running registry.
type Handle struct {
	Mode    string `json:"mode"`               // "systemd", "pgroup" or "jobobject"
	Unit    string `json:"unit,omitempty"`     // systemd scope
	PID     int    `json:"pid,omitempty"`      // job leader
	PGID    int    `json:"pgid,omitempty"`     // pgroup mode
	Start   uint64 `json:"start,omitempty"`    // leader start token
	JobName string `json:"job_name,omitempty"` // Windows named Job Object
}

// JobSpec says how to start a job.
type JobSpec struct {
	ID       string
	Unit     string // systemd unit name to use
	Slice    string
	Cmd      []string
	Dir      string
	Env      []string
	OOMAdj   int    // Linux oom_score_adj
	Self     string // path of the ramroom executable (systemd mode runs `ramroom _exec` inside the scope)
	StopWait int    // seconds systemd waits after SIGTERM (TimeoutStopSec)
	Stdin    io.Reader
	Stdout   io.Writer
	Stderr   io.Writer
	// Background: no console/terminal to share (--detach). On Windows this
	// means a graceful stop is impossible (spec-ramd-go §2.3).
	Background bool
}

// Running is a job this process started; Wait blocks until it ends.
type Running interface {
	Handle() Handle
	Wait() (exitCode int, err error)
	// Signal forwards an interrupt the supervisor itself received.
	Interrupt() error
	// MaxRSSMB: the leader's own peak from wait4 (0 if the platform has none).
	MaxRSSMB() float64
}

// Usage of one job, in MB. PeakMB is 0 when the platform keeps no peak (the
// caller then keeps the maximum of its own samples).
type Usage struct {
	WorkingSet              bool
	RawCurrentMB, RawPeakMB float64 // diagnostic cgroup counters
	CurMB                   float64
	PeakMB                  float64
	OK                      bool
}

// MemoryStat holds cgroup v2 memory.stat byte counters converted to MB.
type MemoryStat struct {
	AnonMB, FileMB, InactiveFileMB, ShmemMB float64
}

// CgroupMemoryReader supplies optional systemd diagnostics. A nil stat means
// memory.stat was unreadable. Slice current and stat can fail independently.
type CgroupMemoryReader interface {
	JobMemoryStat(unit string) (slice string, stat *MemoryStat)
	SliceMemoryStat(slice string) (currentMB *float64, stat *MemoryStat)
}

// CgroupLimit is a process-group client's budget at join time. Room can be
// zero, and the tightest headroom may come from a different layer than LimitMB.
type CgroupLimit struct {
	LimitMB float64 `json:"limit_mb"`
	RoomMB  float64 `json:"room_mb"`
}

// WorkloadMemory selects the Linux memory source at config load and refreshes
// a process-group client's reported headroom during admission.
type WorkloadMemory interface {
	SetMemoryScope(slice string, run bool)
	ClientBudget(pid int, start uint64, totalMB float64, reported *CgroupLimit) *CgroupLimit
}

// Platform is everything ramroom needs from the OS.
type Platform interface {
	Name() string
	Memory() (MemInfo, error)
	Start(spec JobSpec) (Running, error)
	Usage(h Handle) Usage
	Alive(h Handle) bool
	// Stop: graceful asks the job to finish (SIGTERM / CTRL_BREAK); force kills it.
	Stop(h Handle, force bool) error
	SupportsFreeze() bool
	Freeze(h Handle, on bool) error
	OOMKills(h Handle) int
	Procs() ([]Proc, error)
	ProcAlive(pid int, start uint64) bool
	// StartedMinAgo: how long ago p started, in minutes (+Inf if unknown).
	StartedMinAgo(p Proc) float64
	// StopProc stops one process (and, for force=false, gives it the chance to clean up).
	StopProc(pid int, start uint64, force bool) error
	SetOOMAdj(pid int, v int) bool
	// Units (Linux systemd only; others return nil / false).
	UnitActive(unit string) bool
	StopUnit(unit string) error
	UnitInfo(unit string) UnitInfo
	SliceUnits(slice string) []SliceUnit
	SliceRoomMB(slice string, budgetMB float64) (float64, bool)
	UnitOfPID(pid int) string
	// Detach returns process attributes that make a child outlive this
	// process and its terminal (--detach, auto-started daemon).
	StartDetached(argv []string, dir string, env []string, logPath string) (int, error)
	// OpenTerminal runs argv in a new terminal window/tab (ramroom resume, spec-ramd-go §6.2).
	// Returns where it went, or ErrUnsupported (the caller prints the command instead).
	OpenTerminal(title, tmuxSession, cwd string, argv []string) (string, error)
	OOMSource
}

// SelfOOMCounter is implemented where ramroom can read the OOM-kill count of
// the cgroup it runs in itself (Linux cgroup v2 memory.events oom_kill). In
// process-group mode a job lives in that same cgroup, so a kill by a container
// limit shows there (spec-ramd-go §16.11 follow-up). ok=false = not readable.
type SelfOOMCounter interface {
	SelfOOMKills() (n int, ok bool)
}

// UnitInfo is what the daemon needs to know about a stop_first unit.
type UnitInfo struct {
	Active     bool
	MB         float64
	StartedMin float64
}

// SliceUnit is one unit inside the slice ramroom starts jobs in.
type SliceUnit struct {
	Unit       string  `json:"unit"`
	MB         float64 `json:"mb"`
	StartedAge float64 `json:"started_age_s"`
}

// OOMEvent is one record of the operating system killing (or nearly killing)
// a program for lack of memory (`ramroom survey`, spec-ramd-go §6.5).
type OOMEvent struct {
	T    time.Time `json:"t"`
	Proc string    `json:"proc"`
	PID  int       `json:"pid,omitempty"`
	MB   float64   `json:"mb,omitempty"`
	// Kind: "machine" (the whole machine ran out), "limit" (a cgroup/job limit
	// was hit), or "low-memory" (Windows low virtual memory warning).
	Kind string `json:"kind"`
}

// OOMSource reads the platform's log of out-of-memory kills since a time.
type OOMSource interface {
	// OOMEvents returns ErrUnsupported where ramroom does not know where the
	// platform keeps such records.
	OOMEvents(since time.Time) ([]OOMEvent, error)
}
