//go:build linux

package plat

import (
	"bufio"
	"bytes"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mcpware/ramroom/internal/logx"
)

type linux struct {
	pg        *pgTracker
	systemd   bool
	userCG    string
	pageMB    float64
	clkTck    float64
	bootEpoch float64
	cgRoot    string // /sys/fs/cgroup (spec-ramd-go §16.11)
	cgSelf    string // /proc/self/cgroup
	cgMu      sync.Mutex
	cgLogged  string // last cgroup reading logged, so each state is logged once
}

// New returns the Linux platform. It uses systemd user scopes when a user
// manager runs (spec-ramd-go §2.2), otherwise process groups.
func New() Platform {
	uid := os.Getuid()
	l := &linux{
		pg:     newPGTracker(),
		userCG: fmt.Sprintf("/sys/fs/cgroup/user.slice/user-%d.slice/user@%d.service", uid, uid),
		pageMB: float64(os.Getpagesize()) / 1048576,
		clkTck: 100, // USER_HZ is 100 on every mainstream Linux build
		cgRoot: "/sys/fs/cgroup",
		cgSelf: "/proc/self/cgroup",
	}
	_, errRun := exec.LookPath("systemd-run")
	_, errCG := os.Stat(l.userCG)
	l.systemd = errRun == nil && errCG == nil && os.Getenv("RAMROOM_NO_SYSTEMD") != "1"
	if b, err := os.ReadFile("/proc/stat"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "btime ") {
				l.bootEpoch, _ = strconv.ParseFloat(strings.TrimSpace(line[6:]), 64)
			}
		}
	}
	return l
}

func (l *linux) Name() string {
	if l.systemd {
		return "linux-systemd"
	}
	return "linux-pgroup"
}

func meminfo() (map[string]float64, error) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]float64{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		fs := strings.Fields(v)
		if len(fs) == 0 {
			continue
		}
		n, _ := strconv.ParseFloat(fs[0], 64)
		out[k] = n / 1024
	}
	return out, sc.Err()
}

func psiSomeAvg10() float64 {
	b, err := os.ReadFile("/proc/pressure/memory")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "some ") {
			for _, f := range strings.Fields(line) {
				if strings.HasPrefix(f, "avg10=") {
					v, _ := strconv.ParseFloat(f[6:], 64)
					return v
				}
			}
		}
	}
	return 0
}

func (l *linux) Memory() (MemInfo, error) {
	mi, err := meminfo()
	if err != nil {
		return MemInfo{}, err
	}
	avail, ok := mi["MemAvailable"]
	if !ok {
		return MemInfo{}, fmt.Errorf("MemAvailable missing from /proc/meminfo")
	}
	out := MemInfo{TotalMB: mi["MemTotal"], AvailMB: avail, SwapFreeMB: mi["SwapFree"],
		Pressure: psiSomeAvg10(), PressureName: "PSI some avg10"}
	return l.withCgroup(out), nil
}

// withCgroup: spec-ramd-go §16.11. Inside a cgroup with a memory limit
// (Docker, devcontainer, systemd scope, CI) the room left under the limit is
// what counts; no limit, unreadable or cgroup v1 keeps MemAvailable. Each
// state is logged once (the first reading, before the log file is set, waits).
func (l *linux) withCgroup(mi MemInfo) MemInfo {
	self, _ := os.ReadFile(l.cgSelf)
	cg, why := readCgroupLimit(l.cgRoot, self, mi.TotalMB)
	l.cgMu.Lock()
	defer l.cgMu.Unlock()
	if why != "" {
		if key := "none:" + why; l.cgLogged != key && logx.Ready() {
			l.cgLogged = key
			logx.Event("cgroup_none", logx.F{"why": why, "available_mb": math.Round(mi.AvailMB)})
		}
		return mi
	}
	out := applyCgroup(mi, cg)
	if key := fmt.Sprintf("limit:%s:%.0f:%d", cg.Path, cg.LimitMB, cg.Layers); l.cgLogged != key && logx.Ready() {
		l.cgLogged = key
		logx.Event("cgroup_limit", logx.F{"cgroup": cg.Path, "limit_mb": cg.LimitMB, "room_mb": cg.RoomMB,
			"layers": cg.Layers, "mem_available_mb": math.Round(mi.AvailMB), "available_mb": math.Round(out.AvailMB)})
	}
	return out
}

// --- jobs --------------------------------------------------------------------------------

type scopeRunning struct {
	cmd *exec.Cmd
	h   Handle
}

func (r *scopeRunning) Handle() Handle    { return r.h }
func (r *scopeRunning) MaxRSSMB() float64 { return 0 } // the scope's memory.peak covers it
func (r *scopeRunning) Wait() (int, error) {
	err := r.cmd.Wait()
	return exitCode(r.cmd, err), nil
}

// Interrupt stops the scope the way the Python ramd's daemon did: systemd sends
// SIGTERM to every process in it once, then SIGKILL after TimeoutStopSec.
func (r *scopeRunning) Interrupt() error {
	if err := systemctl("stop", "--no-block", r.h.Unit); err != nil {
		return r.cmd.Process.Signal(syscall.SIGTERM)
	}
	return nil
}

func (l *linux) Start(spec JobSpec) (Running, error) {
	if !l.systemd {
		// spec-ramd-go §3.3: Linux keeps spec-ramd §3.7 (nice 10, idle I/O, oom_score_adj) without systemd too (QA #8)
		var prefix []string
		if _, err := exec.LookPath("nice"); err == nil {
			prefix = []string{"nice", "-n", "10"}
			if _, err := exec.LookPath("ionice"); err == nil {
				prefix = append(prefix, "ionice", "-c3")
			}
		}
		adj := spec.OOMAdj
		return startPgroup(spec, l.startToken, prefix, func(pid int) {
			os.WriteFile("/proc/"+strconv.Itoa(pid)+"/oom_score_adj", []byte(strconv.Itoa(adj)), 0o644)
		})
	}
	// spec-ramd §3.7 (照舊): scope in the slice, no MemoryMax (soft limit), no swap.
	argv := []string{"systemd-run", "--user", "--scope", "--quiet", "--slice=" + spec.Slice, "--unit=" + spec.Unit,
		"-p", "MemorySwapMax=0", "-p", fmt.Sprintf("TimeoutStopSec=%d", spec.StopWait),
		"nice", "-n", "10", "ionice", "-c3", spec.Self, "_exec", spec.ID, strconv.Itoa(spec.OOMAdj), "--"}
	argv = append(argv, spec.Cmd...)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = spec.Dir, spec.Env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = spec.Stdin, spec.Stdout, spec.Stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &scopeRunning{cmd: cmd, h: Handle{Mode: "systemd", Unit: spec.Unit, PID: cmd.Process.Pid}}, nil
}

func (l *linux) unitCG(unit string, slice string) string {
	return filepath.Join(l.userCG, slice, unit)
}

// cgFor finds the unit's cgroup under any slice of the user manager.
func (l *linux) cgFor(unit string) string {
	m, _ := filepath.Glob(filepath.Join(l.userCG, "*.slice", unit))
	if len(m) > 0 {
		return m[0]
	}
	return filepath.Join(l.userCG, unit)
}

func readInt(p string) (int64, bool) {
	b, err := os.ReadFile(p)
	if err != nil {
		return 0, false
	}
	s := strings.TrimSpace(string(b))
	if s == "max" {
		return 0, false
	}
	v, err := strconv.ParseInt(s, 10, 64)
	return v, err == nil
}

func (l *linux) Usage(h Handle) Usage {
	if h.Mode != "systemd" {
		ps, err := l.procs(false)
		if err != nil {
			return Usage{}
		}
		m := l.pg.members(ps, h)
		if len(m) == 0 {
			return Usage{}
		}
		var mb float64
		for _, p := range m {
			mb += l.rssMB(p.PID)
		}
		return Usage{CurMB: mb, OK: true}
	}
	cg := l.cgFor(h.Unit)
	cur, ok := readInt(filepath.Join(cg, "memory.current"))
	if !ok {
		return Usage{}
	}
	peak, _ := readInt(filepath.Join(cg, "memory.peak"))
	return Usage{CurMB: float64(cur) / 1048576, PeakMB: float64(peak) / 1048576, OK: true}
}

func (l *linux) Alive(h Handle) bool {
	if h.Mode == "systemd" {
		_, err := os.Stat(l.cgFor(h.Unit))
		return err == nil
	}
	ps, _ := l.procs(false)
	return len(l.pg.members(ps, h)) > 0
}

func (l *linux) Stop(h Handle, force bool) error {
	if h.Mode == "systemd" {
		if force {
			return systemctl("kill", "--signal=SIGKILL", h.Unit)
		}
		return systemctl("stop", "--no-block", h.Unit)
	}
	ps, err := l.procs(false)
	if err != nil {
		return err
	}
	return l.pg.stop(ps, h, force)
}

func (l *linux) Freeze(h Handle, on bool) error {
	if h.Mode == "systemd" {
		if on {
			return systemctl("freeze", h.Unit)
		}
		return systemctl("thaw", h.Unit)
	}
	ps, err := l.procs(false)
	return l.pg.freeze(ps, err, h, on)
}

func (l *linux) OOMKills(h Handle) int {
	if h.Mode != "systemd" {
		return 0
	}
	return oomKillsIn(l.cgFor(h.Unit))
}

func oomKillsIn(cg string) int {
	n, _ := readOOMKills(cg)
	return n
}

// readOOMKills: memory.events oom_kill of cg; ok=false when unreadable.
func readOOMKills(cg string) (int, bool) {
	b, err := os.ReadFile(filepath.Join(cg, "memory.events"))
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == "oom_kill" {
			n, err := strconv.Atoi(f[1])
			return n, err == nil
		}
	}
	return 0, false
}

// SelfOOMKills: plat.SelfOOMCounter for the cgroup this process runs in.
func (l *linux) SelfOOMKills() (int, bool) {
	cg := selfCgroup()
	if cg == "" {
		return 0, false
	}
	return readOOMKills(cg)
}

// ScopeResult is read by `ramroom _exec` inside its own scope just before it
// exits: the scope's memory.peak and OOM kills (spec-ramd §3.8).
func ScopeResult() (peakMB float64, oomKills int, ok bool) {
	cg := selfCgroup()
	if cg == "" {
		return 0, 0, false
	}
	peak, ok := readInt(filepath.Join(cg, "memory.peak"))
	if !ok {
		return 0, 0, false
	}
	return float64(peak) / 1048576, oomKillsIn(cg), true
}

func selfCgroup() string {
	b, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return ""
	}
	_, rel, ok := strings.Cut(strings.TrimSpace(string(b)), "::")
	if !ok {
		return ""
	}
	return "/sys/fs/cgroup" + rel
}

func systemctl(args ...string) error {
	out, err := exec.Command("systemctl", append([]string{"--user"}, args...)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl --user %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// --- processes ----------------------------------------------------------------------------

func (l *linux) startToken(pid int) uint64 {
	st, ok := readStat(pid)
	if !ok {
		return 0
	}
	return st.start
}

type pstat struct {
	ppid, pgrp int
	start      uint64
	comm       string
}

func readStat(pid int) (pstat, bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return pstat{}, false
	}
	open := bytes.IndexByte(b, '(')
	close := bytes.LastIndexByte(b, ')')
	if open < 0 || close < 0 {
		return pstat{}, false
	}
	rest := strings.Fields(string(b[close+1:]))
	if len(rest) < 20 {
		return pstat{}, false
	}
	ppid, _ := strconv.Atoi(rest[1])
	pgrp, _ := strconv.Atoi(rest[2])
	start, _ := strconv.ParseUint(rest[19], 10, 64)
	return pstat{ppid: ppid, pgrp: pgrp, start: start, comm: string(b[open+1 : close])}, true
}

func readArgs(pid int) []string {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		return nil
	}
	var out []string
	for _, a := range bytes.Split(b, []byte{0}) {
		if len(a) > 0 {
			out = append(out, string(a))
		}
	}
	return out
}

func (l *linux) rssMB(pid int) float64 {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/statm")
	if err != nil {
		return 0
	}
	f := strings.Fields(string(b))
	if len(f) < 2 {
		return 0
	}
	n, _ := strconv.ParseFloat(f[1], 64)
	return n * l.pageMB
}

func (l *linux) Procs() ([]Proc, error) { return l.procs(true) }

// procs: full=false skips argv and RSS, for working out which pids belong to a job.
func (l *linux) procs(full bool) ([]Proc, error) {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	out := make([]Proc, 0, len(ents))
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		st, ok := readStat(pid)
		if !ok {
			continue
		}
		p := Proc{PID: pid, PPID: st.ppid, PGID: st.pgrp, Start: st.start, Name: st.comm}
		if full {
			p.Args = readArgs(pid)
			if len(p.Args) > 0 {
				p.Name = filepath.Base(p.Args[0])
			}
			p.RSSMB = l.rssMB(pid)
		}
		out = append(out, p)
	}
	return out, nil
}

func (l *linux) StartedMinAgo(p Proc) float64 {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return math.Inf(1)
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return math.Inf(1)
	}
	up, _ := strconv.ParseFloat(f[0], 64)
	return (up - float64(p.Start)/l.clkTck) / 60
}

func isTerminal(fd int) bool { _, err := unix.IoctlGetTermios(fd, unix.TCGETS); return err == nil }

// isForeground: we own the terminal (we are not a background job ourselves).
func isForeground(fd int) bool {
	pg, err := unix.IoctlGetInt(fd, unix.TIOCGPGRP)
	return err == nil && pg == syscall.Getpgrp()
}

func setForeground(fd, pgrp int) { unix.IoctlSetPointerInt(fd, unix.TIOCSPGRP, pgrp) }

func maxRSSToMB(v int64) float64 { return float64(v) / 1024 } // Linux reports KiB

func (l *linux) ProcAlive(pid int, start uint64) bool {
	st, ok := readStat(pid)
	return ok && (start == 0 || st.start == start)
}

func (l *linux) StopProc(pid int, start uint64, force bool) error {
	return unixStopProc(pid, l.ProcAlive(pid, start), force)
}

func (l *linux) SetOOMAdj(pid int, v int) bool {
	p := "/proc/" + strconv.Itoa(pid) + "/oom_score_adj"
	b, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	if strings.TrimSpace(string(b)) == strconv.Itoa(v) {
		return false
	}
	return os.WriteFile(p, []byte(strconv.Itoa(v)), 0o644) == nil
}

// --- units ----------------------------------------------------------------------------------

func (l *linux) UnitActive(unit string) bool {
	if !l.systemd {
		return false
	}
	return exec.Command("systemctl", "--user", "is-active", "--quiet", unit).Run() == nil
}

func (l *linux) StopUnit(unit string) error { return systemctl("stop", "--no-block", unit) }

func (l *linux) UnitInfo(unit string) UnitInfo {
	if !l.systemd {
		return UnitInfo{}
	}
	out, _ := exec.Command("systemctl", "--user", "show", unit, "-p", "ActiveState", "-p", "MemoryCurrent",
		"-p", "ActiveEnterTimestampMonotonic").Output()
	kv := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			kv[k] = v
		}
	}
	ui := UnitInfo{Active: kv["ActiveState"] == "active", StartedMin: 1e9}
	if n, err := strconv.ParseFloat(kv["MemoryCurrent"], 64); err == nil {
		ui.MB = n / 1048576
	}
	if us, err := strconv.ParseFloat(kv["ActiveEnterTimestampMonotonic"], 64); err == nil && us > 0 {
		var ts unix.Timespec
		if clockMonotonic(&ts) == nil {
			now := float64(ts.Sec) + float64(ts.Nsec)/1e9
			ui.StartedMin = (now - us/1e6) / 60
		}
	}
	return ui
}

func clockMonotonic(ts *unix.Timespec) error { return unix.ClockGettime(unix.CLOCK_MONOTONIC, ts) }

func (l *linux) SliceUnits(slice string) []SliceUnit {
	if !l.systemd {
		return nil
	}
	dir := filepath.Join(l.userCG, slice)
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	now := time.Now()
	var out []SliceUnit
	for _, e := range ents {
		n := e.Name()
		if !e.IsDir() || !(strings.HasSuffix(n, ".service") || strings.HasSuffix(n, ".scope")) {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		cur, _ := readInt(filepath.Join(dir, n, "memory.current"))
		// cgroup dir is created when the unit starts (Python ramd used st_ctime the same way)
		ctime := time.Unix(statCtime(fi))
		out = append(out, SliceUnit{Unit: n, MB: float64(cur) / 1048576, StartedAge: now.Sub(ctime).Seconds()})
	}
	return out
}

func statCtime(fi os.FileInfo) (int64, int64) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Ctim.Sec, st.Ctim.Nsec
	}
	return fi.ModTime().Unix(), 0
}

// SliceRoomMB: memory.high (or the configured budget) − memory.current of the
// slice (Python mem.slice_room_mb). ok=false when there is no limit.
func (l *linux) SliceRoomMB(slice string, budgetMB float64) (float64, bool) {
	if !l.systemd {
		return 0, false
	}
	dir := filepath.Join(l.userCG, slice)
	cur, ok := readInt(filepath.Join(dir, "memory.current"))
	if !ok {
		return 0, false
	}
	hi, ok := readInt(filepath.Join(dir, "memory.high"))
	if !ok {
		if budgetMB <= 0 {
			return 0, false
		}
		return budgetMB - float64(cur)/1048576, true
	}
	return float64(hi-cur) / 1048576, true
}

func (l *linux) UnitOfPID(pid int) string {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cgroup")
	if err != nil {
		return ""
	}
	_, rel, ok := strings.Cut(strings.TrimSpace(string(b)), "::")
	if !ok {
		return ""
	}
	return filepath.Base(rel)
}

func (l *linux) StartDetached(argv []string, dir string, env []string, logPath string) (int, error) {
	return unixStartDetached(argv, dir, env, logPath)
}

func (l *linux) OpenTerminal(title, tmuxSession, cwd string, argv []string) (string, error) {
	return tmuxOpen(title, tmuxSession, cwd, argv)
}
