package runner

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mcpware/ramroom/internal/plat"
	"github.com/mcpware/ramroom/internal/sessions"
	"github.com/mcpware/ramroom/internal/state"
	"github.com/mcpware/ramroom/internal/testkit"
)

func TestDeriveLabel(t *testing.T) {
	cases := map[string][]string{
		"16_foo.py":           {"python3", "x/16_foo.py", "--a"},
		"run.py":              {"bash", "-c", "cd /x && nice -n 10 python3 run.py | tee l"},
		"python -m pkg.train": {"bash", "-c", "FOO=1 python -m pkg.train"},
		"pytest":              {"bash", "-c", "uv run pytest -q"},
		"npm build":           {"npm", "run", "build"},
		"zstd":                {"timeout", "60", "zstd", "-19", "f"},
		"train.py":            {`C:\Python312\python.exe`, `C:\work\train.py`},
	}
	for want, argv := range cases {
		if got := DeriveLabel(argv); got != want {
			t.Errorf("DeriveLabel(%q) = %q, want %q", argv, got, want)
		}
	}
}

func TestParseSize(t *testing.T) {
	for in, want := range map[string]float64{"800M": 800, "3G": 3072, "1.5g": 1536, "2GiB": 2048, "512": 512} {
		got, ok, err := ParseSizeMB(in)
		if err != nil || !ok || got != want {
			t.Errorf("ParseSizeMB(%q) = %v %v %v, want %v", in, got, ok, err, want)
		}
	}
	if _, ok, _ := ParseSizeMB(""); ok {
		t.Error("empty size should be unset")
	}
	if _, _, err := ParseSizeMB("lots"); err == nil {
		t.Error("bad size should fail")
	}
}

func admitter(e *testkit.Env) *Admitter { return &Admitter{C: e.C, P: e.F, S: e.S} }

func job(need float64, known bool) *state.Job {
	return &state.Job{ID: "new", NeedMB: need, NeedKnown: known}
}

// spec-ramd §3.5c / T21: a plain job declaring 4096 MB that peaked at 300 MB
// reserves all 4096 for 10 min, then only max(1.5 × peak, 512) − current.
func TestT21ReservationDecays(t *testing.T) {
	e := testkit.New(t)
	young := e.Running("a", 4096, 280, 300, time.Minute, nil)
	if got := math.Round(e.S.UnspentMB([]*state.Job{young})); got != 4096-280 {
		t.Fatalf("young unspent = %v", got)
	}
	old := e.Running("b", 4096, 280, 300, 700*time.Second, nil)
	if got := math.Round(e.S.UnspentMB([]*state.Job{old})); got != 512-280 {
		t.Fatalf("old unspent = %v, want %v", got, 512-280)
	}
	e.SetUsage(old, 280, 1000)
	if got := math.Round(e.S.UnspentMB([]*state.Job{old})); got != 1500-280 {
		t.Fatalf("old unspent after 1000 peak = %v", got)
	}
	small := e.Running("c", 400, 280, 300, 700*time.Second, nil)
	if got := math.Round(e.S.UnspentMB([]*state.Job{small})); got != 400-280 {
		t.Fatalf("never more than declared: %v", got)
	}
	// §3.5b: --checkpoint --restart reserves nothing beyond current use
	rr := e.Running("d", 4096, 100, 100, time.Minute, func(j *state.Job) { j.Checkpoint, j.Restart = true, true })
	if got := e.S.UnspentMB([]*state.Job{rr}); got != 0 {
		t.Fatalf("restartable unspent = %v", got)
	}
}

// T22: a job that does not fit the slice's room waits even when the machine has room.
func TestT22SliceRoom(t *testing.T) {
	e := testkit.New(t)
	a := admitter(e)
	room := 1500.0
	e.F.SliceRoom = &room
	if r := a.TryAdmit(job(2000, true)); !strings.Contains(r, e.C.Slice) {
		t.Fatalf("want slice reason, got %q", r)
	}
	if r := a.TryAdmit(job(1000, true)); r != "" {
		t.Fatalf("1000 MB should fit: %q", r)
	}
	e.F.SliceRoom = nil
	if r := a.TryAdmit(job(2000, true)); r != "" {
		t.Fatalf("no slice limit: %q", r)
	}
}

// T23: no fixed number of big jobs, only real RAM.
func TestT23NoFixedCount(t *testing.T) {
	e := testkit.New(t)
	e.F.Mem.AvailMB = 25000
	for _, id := range []string{"x", "y", "z"} {
		e.Running(id, 3000, 3000, 3000, time.Hour, nil) // using all they reserved: unspent 0
	}
	a := admitter(e)
	if r := a.TryAdmit(job(3000, true)); r != "" {
		t.Fatalf("4th big job should start: %q", r)
	}
	e.F.Mem.AvailMB = 9000
	if r := a.TryAdmit(job(6000, true)); !strings.Contains(r, "RAM 唔夠") {
		t.Fatalf("want RAM reason, got %q", r)
	}
}

// T24: fast lane. A known ≤256 MB job starts while FLOOR/reservations block
// normal jobs, never below HARD_MB, never during an emergency or with a full slice.
func TestT24FastLane(t *testing.T) {
	e := testkit.New(t)
	e.F.Mem.AvailMB = 5000
	e.Running("big", 4000, 1000, 1000, time.Minute, nil) // 3000 unspent
	a := admitter(e)
	if r := a.TryAdmit(job(19, true)); r != "" {
		t.Fatalf("email should pass: %q", r)
	}
	if r := a.TryAdmit(job(19, false)); !strings.Contains(r, "RAM 唔夠") {
		t.Fatalf("never-seen uses normal queue: %q", r)
	}
	if r := a.TryAdmit(job(300, true)); !strings.Contains(r, "RAM 唔夠") {
		t.Fatalf(">256 uses normal queue: %q", r)
	}
	e.F.Mem.AvailMB = 2050
	if r := a.TryAdmit(job(19, true)); !strings.Contains(r, "快線都唔夠位") {
		t.Fatalf("keeps HARD free: %q", r)
	}
	e.F.Mem.AvailMB = 5000
	state.WriteJSON(e.C.DaemonFile(), state.DaemonState{T: float64(e.Now.Unix()), Emergency: true})
	if r := a.TryAdmit(job(19, true)); !strings.Contains(r, "停嘢") {
		t.Fatalf("emergency blocks: %q", r)
	}
	state.WriteJSON(e.C.DaemonFile(), state.DaemonState{T: float64(e.Now.Unix() - 60), Emergency: true})
	if r := a.TryAdmit(job(19, true)); r != "" {
		t.Fatalf("a stale daemon must not block: %q", r)
	}
	room := 10.0
	e.F.SliceRoom = &room
	if r := a.TryAdmit(job(19, true)); !strings.Contains(r, "滿") {
		t.Fatalf("full slice: %q", r)
	}
}

// T25: daily lane ignores research jobs' unspent reservations but keeps real
// slice room and FLOOR.
func TestT25DailyLane(t *testing.T) {
	e := testkit.New(t)
	e.F.Mem.AvailMB = 10000
	room := 2500.0
	e.F.SliceRoom = &room
	e.Running("r", 4000, 1000, 1000, time.Minute, nil) // 3000 unspent
	a := admitter(e)
	if r := a.TryAdmit(job(2000, true)); !strings.Contains(r, e.C.Slice) {
		t.Fatalf("research job waits: %q", r)
	}
	d := job(2000, true)
	d.Daily = true
	if r := a.TryAdmit(d); r != "" || d.Lane != "daily" {
		t.Fatalf("daily passes: %q lane=%q", r, d.Lane)
	}
	big := job(e.C.DailyLaneMaxMB+1000, true)
	big.Daily = true
	if r := a.TryAdmit(big); r == "" || big.Lane == "daily" {
		t.Fatalf("too big for the daily lane")
	}
	room = 1500
	d2 := job(2000, true)
	d2.Daily = true
	if r := a.TryAdmit(d2); !strings.Contains(r, e.C.Slice) {
		t.Fatalf("real slice room: %q", r)
	}
	room = 2500
	e.F.Mem.AvailMB = 5000
	d3 := job(2000, true)
	d3.Daily = true
	if r := a.TryAdmit(d3); !strings.Contains(r, "RAM 唔夠") {
		t.Fatalf("FLOOR kept: %q", r)
	}
}

func TestT25IsDaily(t *testing.T) {
	e := testkit.New(t)
	d := t.TempDir()
	os.MkdirAll(filepath.Join(d, "analysis"), 0o755)
	e.C.DailyDirs = []string{d}
	if !IsDaily(e.C, d, "notes-31") || !IsDaily(e.C, filepath.Join(d, "analysis"), "codex-123") {
		t.Fatal("inside daily dir")
	}
	if IsDaily(e.C, d, "human") || IsDaily(e.C, d, "service") { // T25d: no service lane
		t.Fatal("human/service are not daily")
	}
	if IsDaily(e.C, d+"-other", "x") || IsDaily(e.C, os.TempDir(), "x") {
		t.Fatal("outside")
	}
}

// T18: backfill rules.
func TestT18Backfill(t *testing.T) {
	e := testkit.New(t)
	a := admitter(e)
	ahead := []int{3}
	if r := a.BackfillBlocker(job(500, true), 3, ahead); r != "" {
		t.Fatalf("small job may backfill: %q", r)
	}
	if r := a.BackfillBlocker(job(2500, true), 3, ahead); r == "" {
		t.Fatal("2.5 GB may not backfill")
	}
	human := []int{1}
	if r := a.BackfillBlocker(job(300, true), 3, human); r == "" {
		t.Fatal("agent must not pass a human")
	}
}

// T20: a re-parented background job keeps its owner through env variables.
func TestT20Owner(t *testing.T) {
	e := testkit.New(t)
	tr := sessions.NewTracker(e.C, e.F)
	procs := []plat.Proc{{PID: 12345, PPID: 1, Name: "bash", Args: []string{"bash", "-c", "job"}}}
	env := map[string]string{}
	get := func(k string) string { return env[k] }
	if o := tr.Owner(procs, 12345, get); o != "human" {
		t.Fatalf("no env: %q", o)
	}
	env["CODEX_SESSION_ID"] = "019abcde-1111"
	if o := tr.Owner(procs, 12345, get); o != "codex-019abcde" {
		t.Fatalf("codex: %q", o)
	}
	delete(env, "CODEX_SESSION_ID")
	env["CLAUDECODE"], env["CLAUDE_CODE_SESSION_ID"] = "1", "8a751dee-xxxx"
	if o := tr.Owner(procs, 12345, get); o != "claude-8a751dee" {
		t.Fatalf("claude: %q", o)
	}
	os.MkdirAll(e.C.ClaudeSessionsDir, 0o700)
	os.WriteFile(filepath.Join(e.C.ClaudeSessionsDir, "999999999.json"), []byte(`{"name":"數據救火"}`), 0o600)
	env["CLAUDE_PID"] = "999999999"
	if o := tr.Owner(procs, 12345, get); o != "數據救火" {
		t.Fatalf("named: %q", o)
	}
	env = map[string]string{"CODEX_HOME": "/x"} // a human's CODEX_HOME alone is not an agent
	if o := tr.Owner(procs, 12345, get); o != "human" {
		t.Fatalf("CODEX_HOME: %q", o)
	}
	env = map[string]string{"INVOCATION_ID": "x"}
	if o := tr.Owner(procs, 12345, get); o != "service" {
		t.Fatalf("service: %q", o)
	}
	// parent chain wins
	procs = append(procs, plat.Proc{PID: 200, PPID: 1, Name: "claude", Args: []string{"claude"}})
	procs[0].PPID = 200
	os.WriteFile(filepath.Join(e.C.ClaudeSessionsDir, "200.json"), []byte(`{"name":"研究"}`), 0o600)
	if o := tr.Owner(procs, 12345, get); o != "研究" {
		t.Fatalf("parent chain: %q", o)
	}
}

// T27: reservation follows the recent peak; stale or incomplete daemon
// records fall back to the lifetime peak.
func TestT27RecentPeak(t *testing.T) {
	e := testkit.New(t)
	now := float64(e.Now.Unix())
	j := e.Running("j1", 4096, 280, 3000, time.Hour, nil)
	if got := math.Round(e.S.UnspentMB([]*state.Job{j})); got != 4096-280 {
		t.Fatalf("no record: %v", got)
	}
	var samples [][2]float64
	samples = append(samples, [2]float64{now - 3500, 3000})
	for s := 590.0; s > 0; s -= 10 {
		samples = append(samples, [2]float64{now - s, 300})
	}
	rec := state.UsageRecord{T: now - 2, Since: now - 3590, Samples: samples}
	e.S.WriteUsage("j1", &rec)
	if got := e.S.RecentPeakMB(j); got != 300 {
		t.Fatalf("recent peak = %v", got)
	}
	if got := math.Round(e.S.UnspentMB([]*state.Job{j})); got != 512-280 {
		t.Fatalf("unspent = %v", got)
	}
	stale := rec
	stale.T = now - e.C.UsageStale.Seconds() - 5
	e.S.WriteUsage("j1", &stale)
	if got := e.S.RecentPeakMB(j); got != 3000 {
		t.Fatalf("stale record: %v", got)
	}
	partial := rec
	partial.Since = now - 300
	e.S.WriteUsage("j1", &partial)
	if got := e.S.RecentPeakMB(j); got != 3000 {
		t.Fatalf("window not covered: %v", got)
	}
	young := e.Running("j2", 300, 280, 0, 200*time.Second, nil)
	e.S.WriteUsage("j2", &state.UsageRecord{T: now - 1, Since: now - 199, Samples: [][2]float64{{now - 5, 250}}})
	if got := e.S.RecentPeakMB(young); got != 280 {
		t.Fatalf("current above samples: %v", got)
	}
}

// Learned need = nearest-rank p90 of the last 20 peaks.
func TestT2LearnedNeed(t *testing.T) {
	e := testkit.New(t)
	if _, ok := e.S.LearnedNeedMB("x"); ok {
		t.Fatal("never seen")
	}
	for i := 1; i <= 25; i++ {
		e.S.RecordRun(state.HistoryRec{Label: "x", PeakMB: float64(i * 100)})
	}
	got, _ := e.S.LearnedNeedMB("x") // last 20 = 600..2500, p90 nearest-rank = 18th = 2300
	if got != 2300 {
		t.Fatalf("p90 = %v", got)
	}
}

// Queue order: priority class then arrival; dead clients' tickets vanish.
func TestTicketsOrder(t *testing.T) {
	e := testkit.New(t)
	mk := func(id string, prio int, alive bool) string {
		pid := e.AddProc("ramroom", nil, 1, 1)
		if !alive {
			pid = 99999
		}
		p, _ := e.S.AddTicket(&state.Job{ID: id, ClientPID: pid, ClientStart: uint64(pid)}, prio)
		e.Now = e.Now.Add(time.Second)
		return p
	}
	a := mk("agent", 3, true)
	dead := mk("dead", 1, false)
	h := mk("human", 1, true)
	got := e.S.Tickets()
	if len(got) != 2 || got[0] != h || got[1] != a {
		t.Fatalf("order = %v", got)
	}
	if _, err := os.Stat(dead); !os.IsNotExist(err) {
		t.Fatal("dead ticket should be removed")
	}
}

// T31 (changed 11-27, spec-ramd-go §3 item 6): the --checkpoint note is only
// for big or long jobs; never-seen labels without --mem get none.
func TestT31CheckpointNoteBigOrLong(t *testing.T) {
	cases := []struct {
		name          string
		ckpt, known   bool
		need, longest float64
		want          bool
	}{
		{"has --checkpoint, big and long", true, true, 8000, 9000, false},
		{"never seen, no --mem", false, false, 1024, 0, false},
		{"--mem 7G", false, true, 7168, 0, true},
		{"learned 1024 MB exactly", false, true, 1024, 0, true},
		{"learned 500 MB, short", false, true, 500, 30, false},
		{"small but once ran 10 min", false, true, 200, 600, true},
		{"small, ran 9 min", false, true, 200, 599, false},
	}
	for _, c := range cases {
		if got := CheckpointNote(c.ckpt, c.known, c.need, c.longest); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

// Only the label's last HistoryN runs count for "long".
func TestLabelLongestSecs(t *testing.T) {
	e := testkit.New(t)
	if got := e.S.LabelLongestSecs("x"); got != 0 {
		t.Fatalf("never seen = %v", got)
	}
	e.S.RecordRun(state.HistoryRec{Label: "x", Secs: 5000}) // pushed out by the next HistoryN
	for i := 0; i < e.C.HistoryN; i++ {
		e.S.RecordRun(state.HistoryRec{Label: "x", Secs: float64(10 + i)})
	}
	e.S.RecordRun(state.HistoryRec{Label: "y", Secs: 9999})
	if got, want := e.S.LabelLongestSecs("x"), float64(10+e.C.HistoryN-1); got != want {
		t.Fatalf("longest = %v, want %v", got, want)
	}
}

type pgroupPlatform struct{ *plat.Fake }

func (pgroupPlatform) Name() string { return "linux-pgroup" }

func TestProcessGroupAdmissionPerRequest(t *testing.T) {
	e := testkit.New(t)
	a := admitter(e)
	a.P = pgroupPlatform{e.F}
	j := job(700, true)
	j.ClientLimit = &plat.CgroupLimit{LimitMB: 2048, RoomMB: 2048}
	for i, room := range []float64{2048, 1348, 648, 648} {
		j.ClientLimit.RoomMB = room
		reason := a.Decide(j, 1, 1, nil, j)
		if (reason == "") != (i < 2) {
			t.Fatalf("job %d, %.0f MiB left: %q", i+1, room, reason)
		}
	}
	if got := a.HeadPlan(j).Room; got != 648-273 {
		t.Fatalf("limited head has %.0f MB to offer", got)
	}
	j.ClientLimit.RoomMB = 0
	j.NeedMB = 128
	if a.TryAdmitFast(j) == "" {
		t.Fatal("fast lane admitted a job with zero cgroup headroom")
	}
	j.ClientLimit.RoomMB = 264 // 128 + the 2 GiB hard line (136)
	if reason := a.TryAdmitFast(j); reason != "" {
		t.Fatalf("fast lane: %s", reason)
	}
	if reason := a.Decide(job(4096, true), 1, 1, nil, nil); reason != "" {
		t.Fatalf("unconstrained next client: %s", reason)
	}
	if a.C.FloorMB != 4096 || e.F.Mem.AvailMB != 20000 {
		t.Fatal("request changed daemon defaults")
	}
}

// Exercise the run supervisor's actual join and the daemon's decoded record.
// Only the client has a cgroup limit, so the two ends cannot share a reading.
func TestRunSendsClientBudget(t *testing.T) {
	e, _, setAvail := queueEnv(t)
	setAvail(20000)
	client := pgroupPlatform{plat.NewFake()}
	client.Mem.ClientLimit = &plat.CgroupLimit{LimitMB: 2048, RoomMB: 1377}
	r := New(e.C, client, "ramroom")
	j := job(700, true)
	j.ClientPID = e.AddProc("ramroom", nil, 1, 1)
	if code := r.waitAdmission(j, 1, 2, ""); code != 0 {
		t.Fatalf("join exit %d", code)
	}
	if j.AdmitAvailMB != 1377 {
		t.Fatalf("daemon admitted using %.0f MiB, want the client’s 1377", j.AdmitAvailMB)
	}
	running := e.S.RunningJobs()
	if len(running) != 1 || running[0].ClientLimit == nil || *running[0].ClientLimit != *client.Mem.ClientLimit {
		t.Fatalf("client budget missing from admitted request: %+v", running)
	}
}
