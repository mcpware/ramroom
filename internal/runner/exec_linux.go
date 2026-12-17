//go:build linux

package runner

import (
	"github.com/mcpware/ramroom/internal/msg"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/mcpware/ramroom/internal/logx"
	"github.com/mcpware/ramroom/internal/plat"
	"github.com/mcpware/ramroom/internal/state"
)

// Exec is `ramroom _exec <id> <oom_adj> -- cmd` (spec-ramd §3.8): runs inside the
// systemd scope, forwards signals, then records the scope's memory.peak and
// OOM kills for its supervisor.
func Exec(s *state.Store, id string, oomAdj int, cmd []string) int {
	if err := os.WriteFile("/proc/self/oom_score_adj", []byte(strconv.Itoa(oomAdj)), 0o644); err != nil {
		logx.Event("error", logx.F{"where": "exec_oom_adj", "job": id, "error": err.Error()})
	}
	invocation := plat.ScopeInvocation(id)
	if invocation != "" {
		s.WriteResult(id, state.Result{Pending: true, Invocation: invocation})
	}
	t0 := time.Now()
	c := exec.Command(cmd[0], cmd[1:]...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := c.Start(); err != nil {
		os.Stderr.WriteString(msg.T("ramroom: 開唔到指令 ", "ramroom: cannot start ") + strconv.Quote(cmd[0]) + ": " + err.Error() + "\n")
		s.WriteResult(id, state.Result{Invocation: invocation, RC: 127, Error: err.Error()})
		return 127
	}
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	go func() {
		for sg := range sigs {
			c.Process.Signal(sg)
		}
	}()
	err := c.Wait()
	rc := 0
	if c.ProcessState != nil {
		if ws, ok := c.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			rc = 128 + int(ws.Signal())
		} else {
			rc = c.ProcessState.ExitCode()
		}
	} else if err != nil {
		rc = 127
	}
	res := state.Result{Invocation: invocation, RC: rc, Secs: time.Since(t0).Seconds()}
	peak, ooms, ok := plat.ScopeResult(rc)
	res.OOMKills = ooms
	if ok {
		res.PeakMB = &peak
	}
	if err := s.WriteResult(id, res); err != nil {
		logx.Event("error", logx.F{"where": "write_result", "job": id, "error": err.Error()})
	}
	plat.StopScopeLeftovers(id)
	return rc
}
