//go:build darwin

package plat

import (
	"encoding/binary"
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

type darwin struct {
	pageMB float64
	pg     *pgTracker
}

// New returns the macOS platform: process groups, phys_footprint, compressor
// occupancy as the pressure signal (spec-ramd-go §2.1, §2.2).
func New() Platform {
	ps, err := unix.SysctlUint32("hw.pagesize")
	if err != nil || ps == 0 {
		ps = 16384
	}
	return &darwin{pageMB: float64(ps) / 1048576, pg: newPGTracker()}
}

func (d *darwin) Name() string { return "macos" }

// sysctlNum reads an integer sysctl of any width.
func sysctlNum(name string) (uint64, error) {
	b, err := unix.SysctlRaw(name)
	if err != nil {
		return 0, err
	}
	switch len(b) {
	case 4:
		return uint64(binary.LittleEndian.Uint32(b)), nil
	case 8:
		return binary.LittleEndian.Uint64(b), nil
	}
	return 0, fmt.Errorf("sysctl %s: unexpected size %d", name, len(b))
}

func (d *darwin) Memory() (MemInfo, error) {
	total, err := sysctlNum("hw.memsize")
	if err != nil {
		return MemInfo{}, err
	}
	// hostslot platform_darwin.go / coreslot darwin.go: free + speculative + purgeable + file-backed pages.
	var pages uint64
	for _, n := range []string{"vm.page_free_count", "vm.page_speculative_count", "vm.page_purgeable_count",
		"vm.page_pageable_external_count"} {
		v, err := sysctlNum(n)
		if err != nil {
			return MemInfo{}, fmt.Errorf("sysctl %s: %w", n, err)
		}
		pages += v
	}
	mi := MemInfo{TotalMB: float64(total) / 1048576, AvailMB: float64(pages) * d.pageMB,
		PressureName: "compressor occupancy %"}
	// struct xsw_usage { u64 total, avail, used; u32 pagesize; bool encrypted }
	if b, err := unix.SysctlRaw("vm.swapusage"); err == nil && len(b) >= 24 {
		mi.SwapFreeMB = float64(binary.LittleEndian.Uint64(b[8:16])) / 1048576
	}
	// membrake signals.rs: the kernel declares the compressor exhausted at 98% of either limit.
	ratio := func(a, b string) float64 {
		x, e1 := sysctlNum(a)
		y, e2 := sysctlNum(b)
		if e1 != nil || e2 != nil || y == 0 {
			return 0
		}
		return float64(x) / float64(y) * 100
	}
	seg := ratio("vm.compressor.segment.total", "vm.compressor.segment.limit")
	pg := ratio("vm.compressor.pages_compressed", "vm.compressor.pages_compressed_limit")
	if pg > seg {
		seg = pg
	}
	mi.Pressure = seg
	return mi, nil
}

// --- processes -------------------------------------------------------------------------------

func startOf(k *unix.KinfoProc) uint64 {
	return uint64(k.Proc.P_starttime.Sec)*1_000_000 + uint64(k.Proc.P_starttime.Usec)
}

// footprintMB: proc_pid_rusage(RUSAGE_INFO_V2).ri_phys_footprint, called through
// the proc_info syscall the way coreslot does (no cgo). Activity Monitor's
// "Memory" column; RSS misses compressed/swapped and GPU memory (memguard, macos-oom-guard).
func footprintMB(pid int) float64 {
	const procInfoCallPIDRusage = 9
	const rusageInfoV2 = 2
	const footprintAt = 9 // uint64 index: uuid (2 slots), user, system, pkg_idle, interrupt, pageins, wired, resident, footprint
	var ri [64]uint64
	_, _, errno := unix.Syscall6(unix.SYS_PROC_INFO, procInfoCallPIDRusage, uintptr(pid), rusageInfoV2, 0,
		uintptr(unsafe.Pointer(&ri[0])), unsafe.Sizeof(ri))
	if errno != 0 {
		return 0
	}
	return float64(ri[footprintAt]) / 1048576
}

// procArgs reads kern.procargs2: int32 argc, exec path, NUL padding, argv...
func procArgs(pid int) []string {
	b, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil || len(b) < 4 {
		return nil
	}
	argc := int(binary.LittleEndian.Uint32(b[:4]))
	rest := b[4:]
	i := 0
	for i < len(rest) && rest[i] != 0 { // exec path
		i++
	}
	for i < len(rest) && rest[i] == 0 {
		i++
	}
	var out []string
	for len(out) < argc && i < len(rest) {
		j := i
		for j < len(rest) && rest[j] != 0 {
			j++
		}
		out = append(out, string(rest[i:j]))
		i = j + 1
	}
	return out
}

func (d *darwin) Procs() ([]Proc, error) { return d.procs(true) }

// procs lists processes; full=false skips argv and footprint (cheap: one
// sysctl), for working out which pids belong to a job.
func (d *darwin) procs(full bool) ([]Proc, error) {
	ks, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	out := make([]Proc, 0, len(ks))
	for i := range ks {
		k := &ks[i]
		pid := int(k.Proc.P_pid)
		if pid <= 0 {
			continue
		}
		p := Proc{PID: pid, PPID: int(k.Eproc.Ppid), PGID: int(k.Eproc.Pgid), Start: startOf(k),
			Name: strings.TrimRight(string(k.Proc.P_comm[:]), "\x00")}
		p.Zombie = k.Proc.P_stat == 5 // SZOMB in Darwin sys/proc.h
		if full {
			p.Args = procArgs(pid)
			if len(p.Args) > 0 {
				p.Name = filepath.Base(p.Args[0])
			}
			p.RSSMB = footprintMB(pid)
		}
		out = append(out, p)
	}
	return out, nil
}

func (d *darwin) startToken(pid int) uint64 {
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return 0
	}
	return startOf(k)
}

func (d *darwin) StartedMinAgo(p Proc) float64 {
	if p.Start == 0 {
		return math.Inf(1)
	}
	return (float64(time.Now().UnixMicro()) - float64(p.Start)) / 60e6
}

func isTerminal(fd int) bool { _, err := unix.IoctlGetTermios(fd, unix.TIOCGETA); return err == nil }

func isForeground(fd int) bool {
	pg, err := unix.IoctlGetInt(fd, unix.TIOCGPGRP)
	return err == nil && pg == syscall.Getpgrp()
}

func setForeground(fd, pgrp int) { unix.IoctlSetPointerInt(fd, unix.TIOCSPGRP, pgrp) }

func maxRSSToMB(v int64) float64 { return float64(v) / 1048576 } // macOS reports bytes (getrusage(2))

func (d *darwin) ProcAlive(pid int, start uint64) bool {
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || int(k.Proc.P_pid) != pid {
		return false
	}
	return start == 0 || startOf(k) == start
}

func (d *darwin) StopProc(pid int, start uint64, force bool) error {
	return unixStopProc(pid, d.ProcAlive(pid, start), force)
}

// --- jobs ------------------------------------------------------------------------------------

// Start: no nice/QoS clamp on macOS (membrake exec.rs: a clamp moved work to the
// efficiency cores; a 20 ms sleep took 65-95 ms). spec-ramd-go §3.3.
func (d *darwin) Start(spec JobSpec) (Running, error) {
	return startPgroup(spec, d.startToken, nil, nil)
}

func (d *darwin) Usage(h Handle) Usage {
	ps, err := d.procs(false)
	if err != nil {
		return Usage{}
	}
	m := d.pg.members(ps, h)
	if len(m) == 0 {
		return Usage{}
	}
	var mb float64
	for _, p := range m {
		mb += footprintMB(p.PID)
	}
	return Usage{CurMB: mb, OK: true}
}

func (d *darwin) Alive(h Handle) bool {
	ps, _ := d.procs(false)
	return len(d.pg.members(ps, h)) > 0
}

func (d *darwin) Stop(h Handle, force bool) error {
	ps, err := d.procs(false)
	if err != nil {
		return err
	}
	return d.pg.stop(ps, h, force)
}

func (d *darwin) SupportsFreeze() bool { return true }

func (d *darwin) Freeze(h Handle, on bool) error {
	ps, err := d.procs(false)
	return d.pg.freeze(ps, err, h, on)
}

func (d *darwin) OOMKills(Handle) int                         { return 0 }
func (d *darwin) SetOOMAdj(int, int) bool                     { return false } // jetsam bands need root (membrake README)
func (d *darwin) UnitActive(string) bool                      { return false }
func (d *darwin) StopUnit(string) error                       { return ErrUnsupported }
func (d *darwin) UnitInfo(string) UnitInfo                    { return UnitInfo{} }
func (d *darwin) SliceUnits(string) []SliceUnit               { return nil }
func (d *darwin) SliceRoomMB(string, float64) (float64, bool) { return 0, false }
func (d *darwin) UnitOfPID(int) string                        { return "" }

func (d *darwin) StartDetached(argv []string, dir string, env []string, logPath string) (int, error) {
	return unixStartDetached(argv, dir, env, logPath)
}

// OpenTerminal: tmux if the user has it, otherwise a new Terminal.app window.
func (d *darwin) OpenTerminal(title, tmuxSession, cwd string, argv []string) (string, error) {
	if where, err := tmuxOpen(title, tmuxSession, cwd, argv); err == nil {
		return where, nil
	}
	script := "cd " + shq(cwd) + " && " + shjoin(argv)
	as := `tell application "Terminal" to do script ` + appleQuote(script)
	if out, err := exec.Command("osascript", "-e", as).CombinedOutput(); err != nil {
		return "", fmt.Errorf("osascript: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return "Terminal.app", nil
}

func appleQuote(s string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`) + `"`
}
