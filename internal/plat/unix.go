//go:build linux || darwin

package plat

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

// pgroupRunning is a job started in its own process group (macOS, and Linux
// without a systemd user manager). spec-ramd-go §2.2.
type pgroupRunning struct {
	cmd      *exec.Cmd
	h        Handle
	tty      int // terminal fd we handed to the job, -1 if none
	maxRSSMB float64
}

// startPgroup starts spec in a new process group. prefix (Linux: nice/ionice,
// spec-ramd §3.7) is prepended; after runs on the new pid (Linux: oom_score_adj).
// If stdin is a terminal the job's group becomes the terminal's foreground
// group, so a job that reads the terminal does not stop on SIGTTIN (QA #2).
func startPgroup(spec JobSpec, startToken func(pid int) uint64, prefix []string, after func(pid int)) (Running, error) {
	if len(spec.Cmd) == 0 {
		return nil, errors.New("empty command")
	}
	argv := append(append([]string(nil), prefix...), spec.Cmd...)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = spec.Stdin, spec.Stdout, spec.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	tty := -1
	if f, ok := spec.Stdin.(*os.File); ok && f != nil && !spec.Background && isTerminal(int(f.Fd())) && isForeground(int(f.Fd())) {
		tty = int(f.Fd())
		cmd.SysProcAttr.Foreground = true
		cmd.SysProcAttr.Ctty = 0 // stdin, as numbered in the child
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	pid := cmd.Process.Pid
	if after != nil {
		after(pid)
	}
	return &pgroupRunning{cmd: cmd, tty: tty, h: Handle{Mode: "pgroup", PID: pid, PGID: pid, Start: startToken(pid)}}, nil
}

func (r *pgroupRunning) Handle() Handle { return r.h }

func (r *pgroupRunning) Wait() (int, error) {
	err := r.cmd.Wait()
	if r.tty >= 0 { // take the terminal back (ignoring SIGTTOU while we do)
		signal.Ignore(syscall.SIGTTOU)
		setForeground(r.tty, syscall.Getpgrp())
		signal.Reset(syscall.SIGTTOU)
	}
	if r.cmd.ProcessState != nil { // spec-ramd-go §2.2: the leader's own peak, which polling can miss
		if ru, ok := r.cmd.ProcessState.SysUsage().(*syscall.Rusage); ok {
			r.maxRSSMB = maxRSSToMB(int64(ru.Maxrss))
		}
	}
	return exitCode(r.cmd, err), nil
}

func (r *pgroupRunning) MaxRSSMB() float64 { return r.maxRSSMB }

// Interrupt forwards SIGTERM to the whole group; a frozen member could not
// run its handler, so SIGCONT goes first (oomguard Runner.swift).
func (r *pgroupRunning) Interrupt() error {
	syscall.Kill(-r.h.PGID, syscall.SIGCONT)
	return syscall.Kill(-r.h.PGID, syscall.SIGTERM)
}

func (r *pgroupRunning) StopLeftovers(p Platform, wait time.Duration) (int, error) {
	if r.h.PGID <= 1 || errors.Is(syscall.Kill(-r.h.PGID, 0), syscall.ESRCH) {
		return 0, nil
	}
	ps, err := p.Procs()
	if err != nil {
		return 0, err
	}
	count := 0
	for _, proc := range ps {
		if proc.PID == r.h.PGID && proc.Start != r.h.Start {
			return 0, nil
		}
		if proc.PGID == r.h.PGID && !proc.Zombie {
			count++
		}
	}
	if count == 0 {
		return 0, nil
	}
	if err := p.Stop(r.h, false); err != nil {
		return count, err
	}
	deadline := time.Now().Add(wait)
	for p.Alive(r.h) && time.Now().Before(deadline) {
		time.Sleep(min(time.Second, time.Until(deadline)))
	}
	return count, p.Stop(r.h, true)
}

func exitCode(cmd *exec.Cmd, err error) int {
	if cmd.ProcessState == nil {
		if err != nil {
			return 127
		}
		return 0
	}
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return cmd.ProcessState.ExitCode()
}

// pgTracker finds a job's processes and remembers every member it has seen,
// because a descendant that leaves the group and is re-parented to init /
// launchd can only be found by what was seen before (hostslot platform_unix.go,
// spec-ramd-go §2.2, QA #9).
type pgTracker struct {
	mu   sync.Mutex
	seen map[int]map[int]uint64 // pgid -> pid -> start
}

func newPGTracker() *pgTracker { return &pgTracker{seen: map[int]map[int]uint64{}} }

// members: every live process of the job. Empty if the handle is not filled
// in yet (pgid 0 = kernel threads, QA #3), or if the pgid now belongs to a
// different process (pid reuse, spec-ramd-go §2.3, QA #7): a group id stays
// reserved while any member lives, so a new process with pid = pgid and a
// different start time means the job's group is gone.
func (t *pgTracker) members(procs []Proc, h Handle) []Proc {
	if h.Mode != "pgroup" || h.PGID <= 1 {
		return nil
	}
	byPID := map[int]Proc{}
	kids := map[int][]Proc{}
	for _, p := range procs {
		byPID[p.PID] = p
		kids[p.PPID] = append(kids[p.PPID], p)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if l, ok := byPID[h.PGID]; ok && h.Start != 0 && l.Start != h.Start {
		delete(t.seen, h.PGID)
		return nil
	}
	got := map[int]bool{}
	var out []Proc
	var todo []Proc
	add := func(p Proc) {
		if !got[p.PID] {
			got[p.PID] = true
			out = append(out, p)
			todo = append(todo, p)
		}
	}
	for _, p := range procs {
		if p.PGID == h.PGID {
			add(p)
		}
	}
	for pid, start := range t.seen[h.PGID] {
		if p, ok := byPID[pid]; ok && p.Start == start {
			add(p)
		}
	}
	for len(todo) > 0 {
		p := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		for _, k := range kids[p.PID] {
			if k.Start >= p.Start { // a child cannot predate its parent
				add(k)
			}
		}
	}
	if len(out) == 0 {
		delete(t.seen, h.PGID)
		return nil
	}
	m := map[int]uint64{}
	for _, p := range out {
		m[p.PID] = p.Start
	}
	t.seen[h.PGID] = m
	return out
}

// signal sends sig to the group, and by pid to members that left it.
func (t *pgTracker) signal(procs []Proc, h Handle, sig syscall.Signal) error {
	m := t.members(procs, h)
	if len(m) == 0 {
		return nil
	}
	err := ignoreESRCH(syscall.Kill(-h.PGID, sig))
	for _, p := range m {
		if p.PGID != h.PGID {
			syscall.Kill(p.PID, sig)
		}
	}
	return err
}

func (t *pgTracker) stop(procs []Proc, h Handle, force bool) error {
	if force {
		return t.signal(procs, h, syscall.SIGKILL)
	}
	t.signal(procs, h, syscall.SIGCONT)
	return t.signal(procs, h, syscall.SIGTERM)
}

// freeze stops/continues every member by its own pid (membrake act.rs: never
// the whole group; each member was just re-read with its start time).
func (t *pgTracker) freeze(procs []Proc, err error, h Handle, on bool) error {
	if err != nil {
		return err
	}
	sig := syscall.SIGCONT
	if on {
		sig = syscall.SIGSTOP
	}
	var firstErr error
	for _, p := range t.members(procs, h) {
		if e := syscall.Kill(p.PID, sig); e != nil && !errors.Is(e, syscall.ESRCH) && firstErr == nil {
			firstErr = e
		}
	}
	return firstErr
}

func ignoreESRCH(err error) error {
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

func unixStopProc(pid int, alive bool, force bool) error {
	if !alive {
		return nil
	}
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	return ignoreESRCH(syscall.Kill(pid, sig))
}

// unixStartDetached starts argv in its own session, output to logPath, so it
// outlives the calling shell (spec-ramd-go §1 --detach, §4.5 auto-start).
func unixStartDetached(argv []string, dir string, env []string, logPath string) (int, error) {
	out, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, err
	}
	defer out.Close()
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		return 0, err
	}
	defer devnull.Close()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = dir, env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = devnull, out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	cmd.Process.Release()
	return pid, nil
}

// tmuxOpen opens argv in tmux: a new window in the session it was in, or a
// new session (spec-ramd §6).
func tmuxOpen(title, tmuxSession, cwd string, argv []string) (string, error) {
	if _, err := exec.LookPath("tmux"); err != nil {
		return "", ErrUnsupported
	}
	if tmuxSession == "" {
		tmuxSession = title
	}
	inner := "for v in $(compgen -e | grep -E '^(CLAUDE|AI_AGENT)'); do unset \"$v\"; done; cd " + shq(cwd) + " && exec " + shjoin(argv)
	var args []string
	if exec.Command("tmux", "has-session", "-t", "="+tmuxSession).Run() == nil {
		args = []string{"new-window", "-t", "=" + tmuxSession + ":", "-n", title, "bash", "-lc", inner}
	} else {
		args = []string{"new-session", "-d", "-s", tmuxSession, "bash", "-lc", inner}
	}
	out, err := exec.Command("tmux", args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("tmux: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return "tmux " + tmuxSession, nil
}

func shq(s string) string {
	if s == "" {
		return "''"
	}
	if !strings.ContainsAny(s, " \t\n'\"\\$`;&|<>()*?[]#~!{}") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func shjoin(argv []string) string {
	q := make([]string, len(argv))
	for i, a := range argv {
		q[i] = shq(a)
	}
	return strings.Join(q, " ")
}

func sleepUntil(deadline time.Time, cond func() bool) {
	for time.Now().Before(deadline) && !cond() {
		time.Sleep(200 * time.Millisecond)
	}
}
