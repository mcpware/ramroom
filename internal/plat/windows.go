//go:build windows

package plat

import (
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32                 = windows.NewLazySystemDLL("kernel32.dll")
	procGlobalMemoryStatusEx = kernel32.NewProc("GlobalMemoryStatusEx")
	procGetPerformanceInfo   = kernel32.NewProc("K32GetPerformanceInfo")
	procGetProcessMemoryInfo = kernel32.NewProc("K32GetProcessMemoryInfo")
	procOpenJobObjectW       = kernel32.NewProc("OpenJobObjectW")
)

// PROC_THREAD_ATTRIBUTE_JOB_LIST (Windows 10+): the child starts inside the
// job, so no grandchild can escape before assignment (spec-ramd-go §2.2).
const procThreadAttributeJobList = 0x0002000D

// JobObjectMemoryUsageInformation (class 28, Windows 10+): not in the public
// docs; hostslot and phnt (`// private`) use it. Fallback below if it fails.
const jobObjectMemoryUsageInformation = 28

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

type performanceInfo struct {
	Size              uint32
	CommitTotal       uintptr
	CommitLimit       uintptr
	CommitPeak        uintptr
	PhysicalTotal     uintptr
	PhysicalAvailable uintptr
	SystemCache       uintptr
	KernelTotal       uintptr
	KernelPaged       uintptr
	KernelNonpaged    uintptr
	PageSize          uintptr
	HandleCount       uint32
	ProcessCount      uint32
	ThreadCount       uint32
}

type processMemoryCounters struct {
	Size                       uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

// win keeps every Job Object handle it has opened. A named job can only be
// opened while some handle to it is open; when a job's supervisor dies its
// handle goes, so the daemon holding its own handle is what lets it still
// find and stop the orphan (spec-ramd-go §2.3, E8).
type win struct {
	mu   sync.Mutex
	jobs map[string]windows.Handle
}

// New returns the Windows platform: one named Job Object per job, commit as
// the pressure signal, no freezing (spec-ramd-go §2).
func New() Platform { return &win{jobs: map[string]windows.Handle{}} }

func (w *win) Name() string { return "windows" }

func (w *win) Memory() (MemInfo, error) {
	var ms memoryStatusEx
	ms.Length = uint32(unsafe.Sizeof(ms))
	if r, _, err := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&ms))); r == 0 {
		return MemInfo{}, fmt.Errorf("GlobalMemoryStatusEx: %w", err)
	}
	mi := MemInfo{TotalMB: float64(ms.TotalPhys) / 1048576, AvailMB: float64(ms.AvailPhys) / 1048576,
		PressureName: "commit %"}
	var pi performanceInfo
	pi.Size = uint32(unsafe.Sizeof(pi))
	if r, _, _ := procGetPerformanceInfo.Call(uintptr(unsafe.Pointer(&pi)), uintptr(pi.Size)); r != 0 && pi.CommitLimit > 0 {
		mi.Pressure = float64(pi.CommitTotal) / float64(pi.CommitLimit) * 100
		mi.SwapFreeMB = float64(pi.CommitLimit-pi.CommitTotal) * float64(pi.PageSize) / 1048576
	}
	return mi, nil
}

// --- jobs ------------------------------------------------------------------------------------

func jobName(id string) string { return `Local\ramroom-` + id }

type winRunning struct {
	h          Handle
	job        windows.Handle
	proc       windows.Handle
	background bool
	once       sync.Once
}

func fileHandle(x any, std *os.File) windows.Handle {
	if f, ok := x.(*os.File); ok && f != nil {
		return windows.Handle(f.Fd())
	}
	return windows.Handle(std.Fd())
}

func envBlock(env []string) *uint16 {
	if env == nil {
		return nil
	}
	var b []uint16
	for _, kv := range env {
		u, err := windows.UTF16FromString(kv)
		if err != nil {
			continue
		}
		b = append(b, u...) // includes the terminating NUL
	}
	b = append(b, 0)
	return &b[0]
}

func (w *win) Start(spec JobSpec) (Running, error) {
	if len(spec.Cmd) == 0 {
		return nil, errors.New("empty command")
	}
	exe, err := exec.LookPath(spec.Cmd[0])
	if err != nil {
		return nil, err
	}
	name, _ := windows.UTF16PtrFromString(jobName(spec.ID))
	job, err := windows.CreateJobObject(nil, name)
	if err != nil {
		return nil, fmt.Errorf("CreateJobObject: %w", err)
	}
	// hostslot: background jobs get a lower priority class. No memory limit (soft limit, spec-ramd §3.7).
	var li windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	li.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_PRIORITY_CLASS
	li.BasicLimitInformation.PriorityClass = windows.BELOW_NORMAL_PRIORITY_CLASS
	windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&li)), uint32(unsafe.Sizeof(li)))

	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	defer attrs.Delete()
	jobs := []windows.Handle{job}
	if err := attrs.Update(procThreadAttributeJobList, unsafe.Pointer(&jobs[0]), unsafe.Sizeof(jobs[0])); err != nil {
		windows.CloseHandle(job)
		return nil, fmt.Errorf("job list attribute: %w", err)
	}
	si := windows.StartupInfoEx{}
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESTDHANDLES
	si.StdInput = fileHandle(spec.Stdin, os.Stdin)
	si.StdOutput = fileHandle(spec.Stdout, os.Stdout)
	si.StdErr = fileHandle(spec.Stderr, os.Stderr)
	si.ProcThreadAttributeList = attrs.List()
	for _, h := range []windows.Handle{si.StdInput, si.StdOutput, si.StdErr} {
		windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT)
	}
	flags := uint32(windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_UNICODE_ENVIRONMENT |
		windows.EXTENDED_STARTUPINFO_PRESENT)
	if spec.Background {
		flags |= windows.CREATE_NO_WINDOW
	}
	exe16, _ := windows.UTF16PtrFromString(exe)
	cl16, _ := windows.UTF16PtrFromString(windows.ComposeCommandLine(spec.Cmd))
	var dir16 *uint16
	if spec.Dir != "" {
		dir16, _ = windows.UTF16PtrFromString(spec.Dir)
	}
	var pi windows.ProcessInformation
	err = windows.CreateProcess(exe16, cl16, nil, nil, true, flags, envBlock(spec.Env), dir16, &si.StartupInfo, &pi)
	if err != nil {
		windows.CloseHandle(job)
		return nil, fmt.Errorf("CreateProcess %s: %w", exe, err)
	}
	windows.CloseHandle(pi.Thread)
	return &winRunning{h: Handle{Mode: "jobobject", PID: int(pi.ProcessId), Start: creationTime(pi.Process),
		JobName: jobName(spec.ID)}, job: job, proc: pi.Process, background: spec.Background}, nil
}

func (r *winRunning) Handle() Handle    { return r.h }
func (r *winRunning) MaxRSSMB() float64 { return 0 } // the Job Object peak covers it

func (r *winRunning) Wait() (int, error) {
	windows.WaitForSingleObject(r.proc, windows.INFINITE)
	var code uint32
	windows.GetExitCodeProcess(r.proc, &code)
	return int(code), nil
}

func (r *winRunning) StopLeftovers(_ Platform, _ time.Duration) (int, error) {
	// The leader exited; children it left behind are stopped with the job
	// (hostslot: kill-on-close after the root exits).
	count, _ := activeProcesses(r.job)
	err := windows.TerminateJobObject(r.job, 1)
	r.once.Do(func() {
		windows.CloseHandle(r.proc)
		windows.CloseHandle(r.job)
	})
	return int(count), err
}

// Interrupt: CTRL_BREAK to the job's process group, which only processes
// sharing our console receive (GenerateConsoleCtrlEvent docs). A --detach job
// has no console, so it is terminated (spec-ramd-go §2.3).
func (r *winRunning) Interrupt() error {
	if !r.background {
		if err := windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(r.h.PID)); err == nil {
			return nil
		}
	}
	return windows.TerminateJobObject(r.job, 1)
}

func openJobRaw(name string) (windows.Handle, error) {
	n, _ := windows.UTF16PtrFromString(name)
	const access = 0x0004 | 0x0008 // JOB_OBJECT_QUERY | JOB_OBJECT_TERMINATE
	r, _, err := procOpenJobObjectW.Call(access, 0, uintptr(unsafe.Pointer(n)))
	if r == 0 {
		return 0, err
	}
	return windows.Handle(r), nil
}

// job returns a cached handle (do not close it).
func (w *win) job(name string) (windows.Handle, bool) {
	if name == "" {
		return 0, false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if h, ok := w.jobs[name]; ok {
		return h, true
	}
	h, err := openJobRaw(name)
	if err != nil {
		return 0, false
	}
	w.jobs[name] = h
	return h, true
}

// forget closes our handle once the job has no processes left.
func (w *win) forget(name string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if h, ok := w.jobs[name]; ok {
		windows.CloseHandle(h)
		delete(w.jobs, name)
	}
}

func activeProcesses(job windows.Handle) (uint32, bool) {
	var ba basicAccounting
	if windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&ba)),
		uint32(unsafe.Sizeof(ba)), nil) != nil {
		return 0, false
	}
	return ba.ActiveProcesses, true
}

// treeOf: the leader (if it is still the same process) and its descendants.
func (w *win) treeOf(h Handle) []Proc {
	procs, err := w.Procs()
	if err != nil {
		return nil
	}
	kids := map[int][]Proc{}
	var leader *Proc
	for i, p := range procs {
		kids[p.PPID] = append(kids[p.PPID], p)
		if p.PID == h.PID && (h.Start == 0 || p.Start == h.Start) {
			leader = &procs[i]
		}
	}
	if leader == nil {
		return nil
	}
	out := []Proc{*leader}
	for i := 0; i < len(out); i++ {
		for _, k := range kids[out[i].PID] {
			if k.Start >= out[i].Start { // a child cannot predate its parent (guards against pid reuse)
				out = append(out, k)
			}
		}
	}
	return out
}

type jobMemoryUsage struct {
	JobMemory         uint64
	PeakJobMemoryUsed uint64
}

type basicAccounting struct {
	TotalUserTime             int64
	TotalKernelTime           int64
	ThisPeriodTotalUserTime   int64
	ThisPeriodTotalKernelTime int64
	TotalPageFaultCount       uint32
	TotalProcesses            uint32
	ActiveProcesses           uint32
	TotalTerminatedProcesses  uint32
}

func (w *win) Usage(h Handle) Usage {
	job, ok := w.job(h.JobName)
	if !ok {
		var cur float64
		tree := w.treeOf(h)
		for _, p := range tree {
			cur += privateMB(uint32(p.PID))
		}
		return Usage{CurMB: cur, OK: len(tree) > 0}
	}
	if n, ok := activeProcesses(job); ok && n == 0 {
		w.forget(h.JobName)
		return Usage{}
	}
	var mu jobMemoryUsage
	if windows.QueryInformationJobObject(job, jobObjectMemoryUsageInformation, uintptr(unsafe.Pointer(&mu)),
		uint32(unsafe.Sizeof(mu)), nil) == nil {
		return Usage{CurMB: float64(mu.JobMemory) / 1048576, PeakMB: float64(mu.PeakJobMemoryUsed) / 1048576, OK: true}
	}
	// Fallback: documented peak + sum of each member's private commit.
	var li windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	windows.QueryInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&li)),
		uint32(unsafe.Sizeof(li)), nil)
	var cur float64
	for _, pid := range jobPIDs(job) {
		cur += privateMB(pid)
	}
	return Usage{CurMB: cur, PeakMB: float64(li.PeakJobMemoryUsed) / 1048576, OK: true}
}

// jobPIDs reads JOBOBJECT_BASIC_PROCESS_ID_LIST: DWORD NumberOfAssignedProcesses,
// DWORD NumberOfProcessIdsInList, ULONG_PTR ProcessIdList[] (QA #10: the two
// counts share the first pointer-sized slot on 64-bit).
func jobPIDs(job windows.Handle) []uint32 {
	type list struct {
		Assigned uint32
		InList   uint32
		IDs      [1024]uintptr
	}
	var l list
	if windows.QueryInformationJobObject(job, windows.JobObjectBasicProcessIdList, uintptr(unsafe.Pointer(&l)),
		uint32(unsafe.Sizeof(l)), nil) != nil {
		return nil
	}
	n := int(l.InList)
	if n > len(l.IDs) {
		n = len(l.IDs)
	}
	out := make([]uint32, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, uint32(l.IDs[i]))
	}
	return out
}

func memCounters(pid uint32) (processMemoryCounters, bool) {
	var pmc processMemoryCounters
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return pmc, false
	}
	defer windows.CloseHandle(h)
	pmc.Size = uint32(unsafe.Sizeof(pmc))
	r, _, _ := procGetProcessMemoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&pmc)), uintptr(pmc.Size))
	return pmc, r != 0
}

func privateMB(pid uint32) float64 {
	pmc, ok := memCounters(pid)
	if !ok {
		return 0
	}
	return float64(pmc.PagefileUsage) / 1048576
}

func (w *win) Alive(h Handle) bool {
	job, ok := w.job(h.JobName)
	if !ok {
		return len(w.treeOf(h)) > 0
	}
	n, ok := activeProcesses(job)
	if ok && n == 0 {
		w.forget(h.JobName)
	}
	return ok && n > 0
}

// Stop: a graceful stop needs the supervisor's console, so the daemon asks the
// supervisor through ctl/<id>.json (state package) and only force-stops here.
func (w *win) Stop(h Handle, force bool) error {
	if !force {
		return ErrUnsupported
	}
	if job, ok := w.job(h.JobName); ok {
		return windows.TerminateJobObject(job, 1)
	}
	var firstErr error
	for _, p := range w.treeOf(h) { // no handle anywhere: stop the leader's tree by pid
		if err := w.StopProc(p.PID, p.Start, true); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (w *win) SupportsFreeze() bool { return false }

func (w *win) Freeze(Handle, bool) error { return ErrUnsupported }
func (w *win) OOMKills(Handle) int       { return 0 }

// --- processes -------------------------------------------------------------------------------

func creationTime(h windows.Handle) uint64 {
	var c, e, k, u windows.Filetime
	if windows.GetProcessTimes(h, &c, &e, &k, &u) != nil {
		return 0
	}
	return uint64(c.HighDateTime)<<32 | uint64(c.LowDateTime)
}

func startOfPID(pid uint32) uint64 {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	return creationTime(h)
}

func cmdlineOf(pid uint32) []string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(h)
	buf := make([]byte, 8192)
	var n uint32
	if windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, unsafe.Pointer(&buf[0]),
		uint32(len(buf)), &n) != nil {
		return nil
	}
	us := (*windows.NTUnicodeString)(unsafe.Pointer(&buf[0]))
	return splitCommandLine(us.String())
}

func splitCommandLine(s string) []string {
	if s == "" {
		return nil
	}
	p, err := windows.UTF16PtrFromString(s)
	if err != nil {
		return []string{s}
	}
	var argc int32
	argv, err := windows.CommandLineToArgv(p, &argc)
	if err != nil {
		return []string{s}
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(argv)))
	out := make([]string, argc)
	for i := range out {
		out[i] = windows.UTF16PtrToString(&argv[i][0])
	}
	return out
}

func (w *win) Procs() ([]Proc, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	var out []Proc
	for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		pid := pe.ProcessID
		if pid == 0 {
			continue
		}
		p := Proc{PID: int(pid), PPID: int(pe.ParentProcessID), Name: windows.UTF16ToString(pe.ExeFile[:]),
			Start: startOfPID(pid), Args: cmdlineOf(pid)}
		if pmc, ok := memCounters(pid); ok {
			p.RSSMB = float64(pmc.WorkingSetSize) / 1048576
		}
		out = append(out, p)
	}
	return out, nil
}

// StartedMinAgo: Start is a FILETIME (100 ns since 1601).
func (w *win) StartedMinAgo(p Proc) float64 {
	if p.Start == 0 {
		return math.Inf(1)
	}
	unixSec := float64(p.Start)/1e7 - 11644473600
	return (float64(time.Now().UnixNano())/1e9 - unixSec) / 60
}

func (w *win) ProcAlive(pid int, start uint64) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if windows.GetExitCodeProcess(h, &code) != nil || code != 259 /* STILL_ACTIVE */ {
		return false
	}
	return start == 0 || creationTime(h) == start
}

// StopProc: graceful = `taskkill /PID` (asks the windows to close, like
// clicking X); force = TerminateProcess.
func (w *win) StopProc(pid int, start uint64, force bool) error {
	if !w.ProcAlive(pid, start) {
		return nil
	}
	if !force {
		return exec.Command("taskkill", "/PID", fmt.Sprint(pid)).Run()
	}
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.TerminateProcess(h, 1)
}

func (w *win) SetOOMAdj(int, int) bool                     { return false }
func (w *win) UnitActive(string) bool                      { return false }
func (w *win) StopUnit(string) error                       { return ErrUnsupported }
func (w *win) UnitInfo(string) UnitInfo                    { return UnitInfo{} }
func (w *win) SliceUnits(string) []SliceUnit               { return nil }
func (w *win) SliceRoomMB(string, float64) (float64, bool) { return 0, false }
func (w *win) UnitOfPID(int) string                        { return "" }

// StartDetached: no console, own process group, and out of the caller's job
// if that job allows it (Claude Code may run its shell inside a job that is
// killed when the shell ends).
func (w *win) StartDetached(argv []string, dir string, env []string, logPath string) (int, error) {
	out, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, err
	}
	defer out.Close()
	start := func(flags uint32) (int, error) {
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Dir, cmd.Env = dir, env
		cmd.Stdout, cmd.Stderr = out, out
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags, HideWindow: true}
		if err := cmd.Start(); err != nil {
			return 0, err
		}
		pid := cmd.Process.Pid
		cmd.Process.Release()
		return pid, nil
	}
	const detached = 0x00000008 // DETACHED_PROCESS
	base := uint32(detached | windows.CREATE_NEW_PROCESS_GROUP)
	if pid, err := start(base | windows.CREATE_BREAKAWAY_FROM_JOB); err == nil {
		return pid, nil
	}
	return start(base)
}

// OpenTerminal: Windows Terminal tab if available, else a new PowerShell window.
func (w *win) OpenTerminal(title, _ string, cwd string, argv []string) (string, error) {
	if wt, err := exec.LookPath("wt.exe"); err == nil {
		args := append([]string{"-w", "0", "new-tab", "--title", title, "-d", cwd}, argv...)
		if err := exec.Command(wt, args...).Start(); err == nil {
			return "Windows Terminal", nil
		}
	}
	ps := "Set-Location -LiteralPath '" + strings.ReplaceAll(cwd, "'", "''") + "'; & " + psJoin(argv)
	cmd := exec.Command("cmd", "/c", "start", title, "powershell", "-NoExit", "-Command", ps)
	if err := cmd.Start(); err != nil {
		return "", err
	}
	return "PowerShell window", nil
}

func psJoin(argv []string) string {
	q := make([]string, len(argv))
	for i, a := range argv {
		q[i] = "'" + strings.ReplaceAll(a, "'", "''") + "'"
	}
	return strings.Join(q, " ")
}
