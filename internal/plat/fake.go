package plat

import (
	"fmt"
	"sync"
	"time"
)

// Fake is a scriptable platform for logic tests (spec-ramd-go §9.1): tests set
// memory, job usage and processes; Fake records every action taken.
type Fake struct {
	mu        sync.Mutex
	Mem       MemInfo
	Jobs      map[string]*FakeJob // by Handle key
	Proc      []Proc
	Units     map[string]UnitInfo
	Slice     []SliceUnit
	SliceRoom *float64
	UnitOf    map[int]string
	Actions   []string
	OOMAdj    map[int]int
	NoFreeze  bool
	AgeMin    map[int]float64 // StartedMinAgo per pid (default: very old)
	Terminal  []string
	OOM       []OOMEvent // what OOMEvents returns
	OOMErr    error
	// SelfOOM: what SelfOOMKills returns (nil = not readable)
	SelfOOM *int
}

// SelfOOMKills: plat.SelfOOMCounter.
func (f *Fake) SelfOOMKills() (int, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.SelfOOM == nil {
		return 0, false
	}
	return *f.SelfOOM, true
}

// FakeJob is one job's measured state.
type FakeJob struct {
	CurMB, PeakMB float64
	Alive         bool
	Frozen        bool
	OOMKills      int
}

// NewFake returns an empty fake with 30 GB total.
func NewFake() *Fake {
	return &Fake{Mem: MemInfo{TotalMB: 30720, AvailMB: 20000}, Jobs: map[string]*FakeJob{},
		Units: map[string]UnitInfo{}, UnitOf: map[int]string{}, OOMAdj: map[int]int{}, AgeMin: map[int]float64{}}
}

// Key names a handle in Jobs.
func Key(h Handle) string {
	switch {
	case h.Unit != "":
		return h.Unit
	case h.JobName != "":
		return h.JobName
	}
	return fmt.Sprintf("pgid-%d", h.PGID)
}

func (f *Fake) act(s string, a ...any) {
	f.Actions = append(f.Actions, fmt.Sprintf(s, a...))
}

// Did reports whether an action was recorded.
func (f *Fake) Did(s string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, a := range f.Actions {
		if a == s {
			return true
		}
	}
	return false
}

func (f *Fake) Name() string { return "fake" }
func (f *Fake) Memory() (MemInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Mem, nil
}
func (f *Fake) Start(spec JobSpec) (Running, error) {
	return nil, fmt.Errorf("fake platform cannot start processes")
}
func (f *Fake) Usage(h Handle) Usage {
	f.mu.Lock()
	defer f.mu.Unlock()
	j, ok := f.Jobs[Key(h)]
	if !ok || !j.Alive {
		return Usage{}
	}
	return Usage{CurMB: j.CurMB, PeakMB: j.PeakMB, OK: true}
}
func (f *Fake) Alive(h Handle) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	j, ok := f.Jobs[Key(h)]
	return ok && j.Alive
}
func (f *Fake) Stop(h Handle, force bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.act("stop %s force=%v", Key(h), force)
	return nil
}
func (f *Fake) SupportsFreeze() bool { return !f.NoFreeze }

func (f *Fake) Freeze(h Handle, on bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.NoFreeze {
		return ErrUnsupported
	}
	f.act("freeze %s %v", Key(h), on)
	if j, ok := f.Jobs[Key(h)]; ok {
		j.Frozen = on
	}
	return nil
}
func (f *Fake) OOMKills(h Handle) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if j, ok := f.Jobs[Key(h)]; ok {
		return j.OOMKills
	}
	return 0
}
func (f *Fake) Procs() ([]Proc, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Proc(nil), f.Proc...), nil
}
func (f *Fake) StartedMinAgo(p Proc) float64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v, ok := f.AgeMin[p.PID]; ok {
		return v
	}
	return 1e9
}
func (f *Fake) ProcAlive(pid int, start uint64) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.Proc {
		if p.PID == pid && (start == 0 || p.Start == start) {
			return true
		}
	}
	return false
}
func (f *Fake) StopProc(pid int, start uint64, force bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.act("stopproc %d force=%v", pid, force)
	var keep []Proc
	for _, p := range f.Proc {
		if p.PID != pid {
			keep = append(keep, p)
		}
	}
	f.Proc = keep
	return nil
}
func (f *Fake) SetOOMAdj(pid int, v int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.OOMAdj[pid] == v {
		return false
	}
	f.OOMAdj[pid] = v
	return true
}
func (f *Fake) UnitActive(unit string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Units[unit].Active
}
func (f *Fake) StopUnit(unit string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.act("stopunit %s", unit)
	return nil
}
func (f *Fake) UnitInfo(unit string) UnitInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Units[unit]
}
func (f *Fake) SliceUnits(string) []SliceUnit {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]SliceUnit(nil), f.Slice...)
}
func (f *Fake) SliceRoomMB(string, float64) (float64, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.SliceRoom == nil {
		return 0, false
	}
	return *f.SliceRoom, true
}
func (f *Fake) UnitOfPID(pid int) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.UnitOf[pid]
}
func (f *Fake) StartDetached(argv []string, dir string, env []string, logPath string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.act("detach %v", argv)
	return 4242, nil
}
func (f *Fake) OpenTerminal(title, tmuxSession, cwd string, argv []string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Terminal = append(f.Terminal, fmt.Sprintf("%s|%s|%s|%v", title, tmuxSession, cwd, argv))
	return "fake-terminal", nil
}

func (f *Fake) OOMEvents(since time.Time) ([]OOMEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.OOMErr != nil {
		return nil, f.OOMErr
	}
	var out []OOMEvent
	for _, e := range f.OOM {
		if !e.T.Before(since) {
			out = append(out, e)
		}
	}
	return out, nil
}
