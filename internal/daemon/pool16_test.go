package daemon

import (
	"strings"
	"testing"
	"time"

	"github.com/mcpware/ramroom/internal/events"
	"github.com/mcpware/ramroom/internal/plat"
	"github.com/mcpware/ramroom/internal/queue"
	"github.com/mcpware/ramroom/internal/state"
	"github.com/mcpware/ramroom/internal/testkit"
)

// admitThroughQueue puts j in the daemon's queue, runs one decision round and
// reports whether it was admitted; an admitted job is then given a handle and
// usage cur, as its supervisor would after starting it.
func admitThroughQueue(t *testing.T, e *testkit.Env, d *Daemon, j *state.Job, cur float64) bool {
	pid := e.AddProc("ramroom", []string{"ramroom", "run"}, 5, 1)
	j.ClientPID, j.ClientStart = pid, uint64(pid)
	d.Q.Add(&queue.Entry{Job: j, Prio: 3, QueuedAt: float64(e.Now.UnixNano()) / 1e9})
	d.Q.Evaluate()
	for _, w := range d.Q.Snapshot() {
		if w.Job.ID == j.ID {
			return false
		}
	}
	for _, r := range e.S.RunningJobs() {
		if r.ID == j.ID {
			r.Handle = plat.Handle{Mode: "pgroup", PGID: 9000 + pid, PID: 9000 + pid}
			e.F.Jobs[plat.Key(r.Handle)] = &plat.FakeJob{CurMB: cur, PeakMB: cur, Alive: true}
			if err := e.S.RegisterRunning(r); err != nil {
				t.Fatal(err)
			}
			*j = *r
			return true
		}
	}
	t.Fatalf("%s admitted but not registered", j.ID)
	return false
}

// §16.13 item 5 (second part): the new job got in on the shared buffer; then
// A grows past its 3 GB and the machine is in danger: the pooled job is
// stopped first although A is the one over its reservation, and the kill log
// says why.
func TestPool16AcceptancePooledStoppedFirst(t *testing.T) {
	e := testkit.New(t)
	logOf := testkit.CaptureLog(t)
	a := e.Running("A", 3072, 1024, 1024, time.Minute, nil)
	e.Running("B", 3072, 1024, 1024, time.Minute, nil)
	d := newD(e)
	e.F.Mem.AvailMB = e.C.FloorMB + 2048 + 1024
	c := &state.Job{ID: "C", Label: "new", Owner: "agent-C", NeedMB: 1024, NeedKnown: true, NeedSource: "declared"}
	if !admitThroughQueue(t, e, d, c, 900) {
		t.Fatal("C must start at once on the shared buffer")
	}
	if !c.Pooled {
		t.Fatal("C must be marked pooled")
	}
	e.Now = e.Now.Add(30 * time.Second)
	e.SetUsage(a, 3500, 3500) // A grows past its reservation: 428 MB over
	e.F.Mem.AvailMB = e.C.HardMB - 100
	act := d.Step(4, false)
	if act == nil || act.Target != "C" || act.Tier != "4-job" || !strings.Contains(act.Why, "公共緩衝") {
		t.Fatalf("pooled job first: %+v", act)
	}
	kills := logOf("kill")
	if len(kills) != 1 || kills[0]["pooled"] != true || kills[0]["rule"] != "pooled_first" {
		t.Fatalf("kill log %v", kills)
	}
	if act := d.Step(4, false); act == nil || act.Target != "A" {
		t.Fatalf("then the existing rule (most over its reservation): %+v", act)
	}
}

// §16.13 item 2: within a tier, pooled jobs newest first; a restartable
// job's own tier (§4 3–5) still comes before a pooled checkpoint-only job.
func TestPool16PooledOrder(t *testing.T) {
	e := testkit.New(t)
	pooled := func(j *state.Job) { j.Pooled = true }
	e.Running("old-pooled", 1000, 900, 900, 5*time.Minute, pooled)
	e.Running("new-pooled", 1000, 900, 900, time.Minute, pooled)
	e.Running("over", 1000, 5000, 5000, 2*time.Minute, nil)
	e.Running("cr", 1000, 500, 500, time.Minute, func(j *state.Job) { j.Checkpoint, j.Restart = true, true })
	e.Running("ck-pooled", 1000, 500, 500, time.Minute, func(j *state.Job) { j.Checkpoint, j.Pooled = true, true })
	e.Running("ck", 1000, 3000, 3000, time.Minute, func(j *state.Job) { j.Checkpoint = true })
	d := newD(e)
	for i := 0; i < 6; i++ {
		d.Step(4, false)
	}
	want := "3-checkpoint-job:cr,3-checkpoint-job:ck-pooled,3-checkpoint-job:ck,4-job:new-pooled,4-job:old-pooled,4-job:over"
	if got := strings.Join(targets(d), ","); got != want {
		t.Fatalf("order\n got %s\nwant %s", got, want)
	}
}

// sampleFor advances the clock in 10 s steps, letting the daemon sample usage.
func sampleFor(e *testkit.Env, d *Daemon, secs int, each func(i int)) {
	for i := 0; i < secs/10; i++ {
		e.Now = e.Now.Add(10 * time.Second)
		if each != nil {
			each(i)
		}
		d.usage.sample(d, d.S.RunningJobs(), d.nowF())
	}
}

// §16.13 item 5 (third part): with the table in front of it, an AI lowers a
// flat, over-reserved job of another session (with a reason); the waiting job
// then starts. The owner hears why; the log says reserve_by_ai.
func TestPool16AcceptanceAIReserveLetsQueueIn(t *testing.T) {
	e := testkit.New(t)
	logOf := testkit.CaptureLog(t)
	a := e.Running("A", 4096, 1024, 1024, time.Minute, func(j *state.Job) { j.OwnerSession = "S-A" })
	b := e.Running("B", 3072, 1024, 1024, time.Minute, nil)
	d := newD(e)
	d.UseMemoryUsage()
	// Exercise manual release before automatic relief starts.
	sampleFor(e, d, 60, func(i int) { e.SetUsage(b, 1024+float64(i)*20, 1024+float64(i)*20) }) // B keeps growing
	e.F.Mem.AvailMB = 8192
	w := &state.Job{ID: "W", Label: "waiting", Owner: "claude-w", NeedMB: 2048, NeedKnown: true, NeedSource: "declared"}
	if admitThroughQueue(t, e, d, w, 0) {
		t.Fatal("W must wait: 8192 − 3072 buffer − 2048 < 4096")
	}
	rows := d.tableRows()
	if len(rows) != 2 || rows[0].ID != "A" || rows[0].Trend != "flat" || rows[0].OverMB != 4096-1024 || rows[1].Trend != "rising" {
		t.Fatalf("table %+v", rows)
	}
	by := ReserveBy{Owner: "claude-w", Session: "S-W"}
	if r := d.reserve("A", "1536M", by); r.OK || !strings.Contains(r.Text, "--why") {
		t.Fatalf("an AI lowering another session's job without a reason is refused: %+v", r)
	}
	by.Why = "flat at 1.0G for 1 min; my job needs 2G"
	if r := d.reserve("A", "1536M", by); !r.OK {
		t.Fatalf("refused: %+v", r)
	}
	d.Q.Evaluate()
	if len(d.Q.Snapshot()) != 0 {
		t.Fatalf("W must start once A is lowered (buffer now B's): %+v", d.Q.Snapshot())
	}
	ev := logOf("reserve_by_ai")
	if len(ev) != 1 || ev[0]["job"] != "A" || ev[0]["by"] != "claude-w" || ev[0]["reason"] != by.Why || ev[0]["after_mb"] != 1536.0 {
		t.Fatalf("log %v", ev)
	}
	notes := events.Since(e.C.EventsFile(), 0)
	if len(notes) != 1 || notes[0].Session != "S-A" || !strings.Contains(notes[0].Text, by.Why) || !strings.Contains(notes[0].Text, "claude-w") {
		t.Fatalf("owner notice %+v", notes)
	}
	_ = a
}

// §16.13 item 3: what an AI may and may not do with `ramroom reserve`.
func TestPool16ReserveRules(t *testing.T) {
	e := testkit.New(t)
	logOf := testkit.CaptureLog(t)
	e.Running("J", 4096, 1024, 1024, time.Minute, func(j *state.Job) { j.Owner = "claude-own" })
	d := newD(e)
	other := ReserveBy{Owner: "claude-x", Why: "looks idle"}
	if r := d.reserve("J", "5G", other); r.OK || !strings.Contains(r.Text, "唔可以調高") {
		t.Fatalf("an AI never raises another session's job: %+v", r)
	}
	if r := d.reserve("J", "512M", other); r.OK || !strings.Contains(r.Text, "低過佢而家用緊") {
		t.Fatalf("never below current use: %+v", r)
	}
	if len(logOf("reserve_refused")) != 2 {
		t.Fatalf("refusals are logged: %v", logOf("reserve_refused"))
	}
	if r := d.reserve("J", "3G", ReserveBy{Owner: "claude-own"}); !r.OK {
		t.Fatalf("its own job needs no reason: %+v", r)
	}
	if r := d.reserve("J", "2G", ReserveBy{Owner: "human"}); !r.OK {
		t.Fatalf("a person needs no reason: %+v", r)
	}
	if r := d.reserve("J", "1.5G", ReserveBy{}); !r.OK {
		t.Fatalf("an older client (no owner sent) is treated as before: %+v", r)
	}
	if len(logOf("reserve_by_ai")) != 0 || len(logOf("reserve_manual")) != 3 {
		t.Fatalf("logs %v %v", logOf("reserve_by_ai"), logOf("reserve_manual"))
	}
	// same session id = its own job even under another name
	e.Running("K", 4096, 1024, 1024, time.Minute, func(j *state.Job) { j.Owner, j.OwnerSession = "name-1", "S-1" })
	if r := d.reserve("K", "2G", ReserveBy{Owner: "claude-1234", Session: "S-1"}); !r.OK {
		t.Fatalf("own session: %+v", r)
	}
	if r := d.reserve("K", "1.5G", ReserveBy{Owner: "codex-77", Session: "S-2"}); r.OK {
		t.Fatalf("a Codex session lowering another's job without a reason: %+v", r)
	}
}

// §16.13 item 3: the table is sorted by over-reserved, at most 5 rows, and
// status.json carries trend and over_reserved_mb for every job.
func TestPool16TableRowsAndStatus(t *testing.T) {
	e := testkit.New(t)
	for i, over := range []float64{100, 3000, 700, 50, 2000, 1500} {
		e.Running(string(rune('a'+i)), 1024+over, 1024, 1024, time.Minute, nil)
	}
	d := newD(e)
	d.UseMemoryUsage()
	sampleFor(e, d, 60, nil)
	rows := d.tableRows()
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	if strings.Join(ids, "") != "befca" {
		t.Fatalf("rows %v", ids)
	}
	mi, _ := d.mem()
	d.writeStatus(mi, d.S.RunningJobs(), nil)
	var st Status
	state.ReadJSON(e.C.StatusFile(), &st)
	if len(st.Jobs) != 6 {
		t.Fatalf("jobs %v", st.Jobs)
	}
	for _, j := range st.Jobs {
		if j["trend"] != "flat" || j["over_reserved_mb"] == nil {
			t.Fatalf("status job %v", j)
		}
	}
	if v := d.view(e.S.RunningJobs()[0]); v.Trend == "" {
		t.Fatalf("view %+v", v)
	}
}

// On the original three-minute trace the queue now clears without an agent
// manually changing another session's reservation.
func TestStableJobReleasesQueue(t *testing.T) {
	e := testkit.New(t)
	e.Running("A", 4096, 1024, 1024, time.Minute, nil)
	b := e.Running("B", 3072, 1024, 1024, time.Minute, nil)
	d := newD(e)
	d.UseMemoryUsage()
	sampleFor(e, d, 200, func(i int) { m := 1024 + float64(i)*20; e.SetUsage(b, m, m) })
	e.F.Mem.AvailMB = 8192
	w := &state.Job{ID: "W", Label: "waiting", Owner: "agent", NeedMB: 2048, NeedKnown: true, NeedSource: "declared"}
	if !admitThroughQueue(t, e, d, w, 0) || !w.Pooled {
		t.Fatal("stable overestimate should release the waiting job")
	}
}
