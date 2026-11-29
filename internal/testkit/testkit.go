// Package testkit builds a fake machine for logic tests.
package testkit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mcpware/ramroom/internal/config"
	"github.com/mcpware/ramroom/internal/logx"
	"github.com/mcpware/ramroom/internal/msg"
	"github.com/mcpware/ramroom/internal/plat"
	"github.com/mcpware/ramroom/internal/state"
)

// Env is a config, fake platform and store sharing one temp state dir.
type Env struct {
	C   *config.Config
	F   *plat.Fake
	S   *state.Store
	Now time.Time
	pid int
}

// New returns an Env at a fixed time.
func New(t *testing.T) *Env {
	msg.SetLang("yue") // the logic tests were written against the Cantonese messages
	c := config.ForTest(t.TempDir())
	if err := c.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	f := plat.NewFake()
	e := &Env{C: c, F: f, Now: time.Unix(1_800_000_000, 0), pid: 1000}
	e.S = state.New(c, f)
	e.S.Now = func() time.Time { return e.Now }
	return e
}

// Clock returns the Env's clock (for other packages' Now fields).
func (e *Env) Clock() func() time.Time { return func() time.Time { return e.Now } }

// AddProc adds a live process and returns its pid.
func (e *Env) AddProc(name string, args []string, rss float64, ppid int) int {
	e.pid++
	e.F.Proc = append(e.F.Proc, plat.Proc{PID: e.pid, PPID: ppid, PGID: e.pid, Start: uint64(e.pid), Name: name,
		Args: args, RSSMB: rss})
	return e.pid
}

// Running registers a running ramroom job using cur MB now (peak = lifetime peak, 0 = none).
func (e *Env) Running(id string, need, cur, peak float64, admittedAgo time.Duration, mod func(*state.Job)) *state.Job {
	pid := e.AddProc("ramroom", []string{"ramroom", "run"}, 5, 1)
	j := &state.Job{ID: id, Label: "label-" + id, Owner: "agent-" + id, NeedMB: need, NeedKnown: true, ClientPID: pid,
		ClientStart: uint64(pid), AdmittedAt: float64(e.Now.Add(-admittedAgo).UnixNano()) / 1e9,
		Handle: plat.Handle{Mode: "pgroup", PGID: 5000 + pid, PID: 5000 + pid}}
	if mod != nil {
		mod(j)
	}
	e.F.Jobs[plat.Key(j.Handle)] = &plat.FakeJob{CurMB: cur, PeakMB: peak, Alive: true}
	if err := e.S.RegisterRunning(j); err != nil {
		panic(err)
	}
	return j
}

// SetUsage changes a running job's usage.
func (e *Env) SetUsage(j *state.Job, cur, peak float64) {
	fj := e.F.Jobs[plat.Key(j.Handle)]
	fj.CurMB, fj.PeakMB = cur, peak
}

// CaptureLog points the event log at a temp file for this test and returns a
// reader of the events of one kind (each line decoded).
func CaptureLog(t *testing.T) func(kind string) []map[string]any {
	p := filepath.Join(t.TempDir(), "ramroom.log")
	logx.SetFile(p)
	logx.Configure(5, true)
	t.Cleanup(func() { logx.SetFile("") })
	return func(kind string) []map[string]any {
		b, _ := os.ReadFile(p)
		var out []map[string]any
		for _, line := range strings.Split(string(b), "\n") {
			var m map[string]any
			if json.Unmarshal([]byte(line), &m) == nil && m["event"] == kind {
				out = append(out, m)
			}
		}
		return out
	}
}
