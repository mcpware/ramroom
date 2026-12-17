//go:build e2e

// End-to-end tests (spec-ramd-go §9.2): the real ramroom binary, real processes,
// a throw-away state dir and config. On Linux with a systemd user manager the
// jobs run in "ramroomtest.slice"; set RAMROOM_NO_SYSTEMD=1 to test process groups.
// Every test job is a `ramroom _hog` of at most 1.5 GB.
//
//	go test -tags e2e -v ./e2e/
package e2e

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

var bin string

// socketDir is the short folder a daemon puts its socket in when the state
// dir's path is too long for one (config.shortSocketDir; macOS temp dirs).
func socketDir() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(os.TempDir(), "ramroom")
	}
	return fmt.Sprintf("/tmp/ramroom-%d", os.Getuid())
}

// runTests runs the tests and removes the short socket folder afterwards if
// it is empty. A stopping daemon removes it itself since front-end QA N2;
// this covers daemons killed with -9. It used to be removed only if the run
// had created it, but the config unit test created it first (QA N2), so on
// a machine that ran the unit suites before the e2e it was never removed.
func runTests(m *testing.M) int {
	code := m.Run()
	os.Remove(socketDir()) // only succeeds when empty: another daemon's socket keeps it
	return code
}

func TestMain(m *testing.M) {
	if b := os.Getenv("RAMROOM_E2E_BIN"); b != "" { // a prebuilt binary (machines without Go, e.g. Windows/Mac test runs)
		bin = b
		os.Exit(runTests(m))
	}
	dir, _ := os.MkdirTemp("", "ramroom-e2e-bin")
	bin = filepath.Join(dir, "ramroom")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", bin, "../cmd/ramroom").CombinedOutput(); err != nil {
		fmt.Println(string(out))
		os.Exit(1)
	}
	code := runTests(m)
	os.RemoveAll(dir)
	os.Exit(code)
}

type env struct {
	t     *testing.T
	dir   string
	avail string // file holding the fake available MB
	vars  []string
	// The queue lives in the daemon (spec-ramd-go §13.2), so the first `run`
	// starts one for the test unless the test manages daemons itself.
	daemon       *exec.Cmd
	manualDaemon bool
}

func newEnv(t *testing.T, extraConfig string) *env {
	dir := t.TempDir()
	e := &env{t: t, dir: dir, avail: filepath.Join(dir, "avail")}
	os.WriteFile(e.avail, []byte("30000"), 0o600)
	cfg := filepath.Join(dir, "config.toml")
	os.WriteFile(cfg, []byte("slice = \"ramroomtest.slice\"\nfloor_mb = 4096.0\nhard_mb = 2048.0\nreap_idle_claude_sessions = false\nlog_detail = \"full\"\n"+extraConfig), 0o600)
	e.vars = append(os.Environ(),
		"RAMROOM_STATE_DIR="+filepath.Join(dir, "state"), "RAMROOM_CONFIG="+cfg, "RAMROOM_TEST_AVAILABLE_MB=@"+e.avail,
		"RAMROOM_TEST_PRESSURE=0", "RAMROOM_NO_AUTOSTART=1", "RAMROOM_TEST_SETTLE_S=1", "RAMROOM_TEST_JOB_STOP_TIMEOUT_S=5",
		"RAMROOM_CLAUDE_SESSIONS_DIR="+filepath.Join(dir, "sessions"), "CLAUDE_CODE_SESSION_ID=",
		"RAMROOM_TEST_OWNER=agent-e2e", "CODEX_THREAD_ID=", "CODEX_SESSION_ID=", "RAMROOM_JOB_ID=", "RAMROOM_JOB_SCOPE=")
	return e
}

func (e *env) setAvail(mb int) { os.WriteFile(e.avail, []byte(fmt.Sprint(mb)), 0o600) }

func (e *env) cmd(extra []string, args ...string) *exec.Cmd {
	if len(args) > 0 && args[0] == "run" && e.daemon == nil && !e.manualDaemon {
		e.startDaemon()
	}
	c := exec.Command(bin, args...)
	c.Env = append(append([]string(nil), e.vars...), extra...)
	c.Dir = e.dir
	return c
}

func (e *env) run(extra []string, args ...string) (string, int) {
	out, err := e.cmd(extra, args...).CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		e.t.Fatal(err)
	}
	return string(out), code
}

func (e *env) log() []map[string]any {
	f, err := os.Open(filepath.Join(e.dir, "state", "ramroom.log"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []map[string]any
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		var m map[string]any
		if json.Unmarshal(sc.Bytes(), &m) == nil {
			out = append(out, m)
		}
	}
	return out
}

func (e *env) events(kind string) []map[string]any {
	var out []map[string]any
	for _, m := range e.log() {
		if m["event"] == kind {
			out = append(out, m)
		}
	}
	return out
}

// history: finished runs, from the job_end log lines (history.jsonl is no
// longer written, spec-ramd-go §13.3; the e2e config logs in full detail).
func (e *env) history() []map[string]any { return e.events("job_end") }

func waitFor(t *testing.T, what string, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// startDaemon runs a daemon for the test and stops it at cleanup.
func (e *env) startDaemon(extra ...string) *exec.Cmd {
	if e.daemon != nil {
		return e.daemon
	}
	d := e.cmd(extra, "daemon")
	e.daemon = d
	logf, _ := os.Create(filepath.Join(e.dir, "daemon.out"))
	d.Stdout, d.Stderr = logf, logf
	if err := d.Start(); err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() {
		interrupt(d.Process) // Windows cannot send os.Interrupt to another process: it kills
		d.Wait()
		logf.Close()
	})
	waitFor(e.t, "daemon.json", 10*time.Second, func() bool {
		_, err := os.Stat(filepath.Join(e.dir, "state", "daemon.json"))
		return err == nil
	})
	return d
}

func hog(mb int, hold float64, extra ...string) []string {
	return append([]string{"--", bin, "_hog", "--mb", fmt.Sprint(mb), "--hold", fmt.Sprint(hold)}, extra...)
}

// E13: unconfigured ramroom refuses to start jobs.
func TestE13Unconfigured(t *testing.T) {
	e := newEnv(t, "")
	out, code := e.run([]string{"RAMROOM_CONFIG=" + filepath.Join(e.dir, "missing.toml")}, append([]string{"run"}, hog(1, 0)...)...)
	if code != 78 || !strings.Contains(out, "ramroom setup") {
		t.Fatalf("code %d out %s", code, out)
	}
	out, code = e.run([]string{"RAMROOM_CONFIG=" + filepath.Join(e.dir, "new.toml")}, "setup", "--defaults")
	if code != 0 || !strings.Contains(out, "settings written") {
		t.Fatalf("setup: %d %s", code, out)
	}
	if _, code := e.run([]string{"RAMROOM_CONFIG=" + filepath.Join(e.dir, "new.toml")}, append([]string{"run"}, hog(1, 0)...)...); code != 0 {
		t.Fatalf("after setup run should work: %d", code)
	}
}

// Exit code and output pass through; cwd and env are inherited.
func TestPassThrough(t *testing.T) {
	e := newEnv(t, "")
	argv := []string{"sh", "-c", "echo $FOO; pwd; exit 3"}
	if runtime.GOOS == "windows" {
		argv = []string{"cmd", "/c", "echo %FOO% & cd & exit 3"}
	}
	out, code := e.run([]string{"FOO=bar"}, append([]string{"run", "--label", "pt", "--"}, argv...)...)
	if code != 3 || !strings.Contains(out, "bar") || !strings.Contains(out, e.dir) {
		t.Fatalf("code %d out %s", code, out)
	}
}

// E1: queue until memory frees; --max-wait gives up with 75.
func TestE1Queue(t *testing.T) {
	e := newEnv(t, "")
	e.setAvail(1000)
	c := e.cmd(nil, append([]string{"run", "--label", "q"}, hog(50, 0)...)...)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "queue_wait", 10*time.Second, func() bool { return len(e.events("queue_wait")) > 0 })
	if len(e.events("admit")) != 0 {
		t.Fatal("admitted with 1000 MB free")
	}
	e.setAvail(30000)
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}
	if len(e.events("admit")) != 1 {
		t.Fatal("not admitted after memory freed")
	}
	e.setAvail(1000)
	_, code := e.run(nil, append([]string{"run", "--max-wait", "2", "--label", "q2"}, hog(50, 0)...)...)
	if code != 75 {
		t.Fatalf("max-wait exit %d", code)
	}
}

// E2 + E3: the peak is learned, and covers the whole process tree.
func TestE2E3PeakOfTree(t *testing.T) {
	e := newEnv(t, "")
	if _, code := e.run(nil, append([]string{"run", "--label", "tree"}, hog(200, 3, "--children", "2")...)...); code != 0 {
		t.Fatal("run failed")
	}
	h := e.history()
	if len(h) != 1 {
		t.Fatalf("history %v", h)
	}
	peak := h[0]["peak_mb"].(float64)
	if peak < 500 || peak > 900 {
		t.Fatalf("tree peak %v, want ≈600 (3 × 200 MB)", peak)
	}
	e.run(nil, append([]string{"run", "--label", "tree"}, hog(10, 0)...)...)
	req := e.events("run_request")
	if need := req[len(req)-1]["need_mb"].(float64); need < 500 {
		t.Fatalf("learned need %v", need)
	}
}

// E11: two clients at once never both take the same free memory.
func TestE11Race(t *testing.T) {
	e := newEnv(t, "")
	e.setAvail(4096 + 1024 + 600) // room for one 1 GB job only
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			e.run(nil, append([]string{"run", "--mem", "1G", "--max-wait", "3", "--label", fmt.Sprint("race", i)}, hog(10, 4)...)...)
		}(i)
	}
	wg.Wait()
	if n := len(e.events("admit")); n != 1 {
		t.Fatalf("%d admitted, want exactly 1", n)
	}
}

// E4/E5/T6: the daemon stops jobs in order; a checkpoint job saves on the
// graceful stop and, with --restart, queues again and finishes.
func TestE4DaemonStopsAndRestarts(t *testing.T) {
	e := newEnv(t, "")
	save := filepath.Join(e.dir, "saved")
	ck := e.cmd(nil, append([]string{"run", "--checkpoint", "--restart", "--label", "ck"},
		hog(300, 600, "--on-term-write", save)...)...)
	ck.Stdout, ck.Stderr = os.Stderr, os.Stderr
	if err := ck.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "ck admitted", 15*time.Second, func() bool { return len(e.events("launch")) == 1 })
	time.Sleep(2 * time.Second)
	e.startDaemon()
	e.setAvail(1500) // below HARD: emergency
	waitFor(t, "kill", 20*time.Second, func() bool { return len(e.events("kill")) > 0 })
	k := e.events("kill")[0]
	if k["tier"] != "3-checkpoint-job" {
		t.Fatalf("first stop %v", k)
	}
	waitFor(t, "checkpoint file", 20*time.Second, func() bool { _, err := os.Stat(save); return err == nil })
	e.setAvail(30000)
	waitFor(t, "relaunch", 30*time.Second, func() bool { return len(e.events("launch")) >= 2 })
	time.Sleep(2 * time.Second) // let _hog install its SIGTERM handler (the queue now admits within ms)
	launches := e.events("launch")
	if out, code := e.run(nil, "stop", launches[len(launches)-1]["job"].(string)); code != 0 { // works on every OS
		t.Fatalf("ramroom stop: %s", out)
	}
	if err := ck.Wait(); err != nil {
		t.Fatalf("supervisor after stop: %v", err)
	}
	var stopped bool
	for _, h := range e.history() {
		if h["stopped_by_ramd"] == true {
			stopped = true
		}
	}
	if !stopped {
		t.Fatal("history should record the ramroom stop")
	}
}

// E6: a runaway job is flagged; with act it is frozen below FLOOR and the owner is told.
func TestE6Runaway(t *testing.T) {
	e := newEnv(t, "guarded_emergency = false\nrunaway_action = \"act\"\n")
	extra := []string{"RAMROOM_TEST_RUNAWAY_WINDOW_S=30", "RAMROOM_TEST_RUNAWAY_MIN_GROWTH_MB=300", "CLAUDE_CODE_SESSION_ID=S-e2e"}
	e.vars = append(e.vars, extra...)
	e.startDaemon()
	c := e.cmd(nil, append([]string{"run", "--detach", "--label", "grow", "--mem", "400M"}, hog(1200, 30, "--rate", "20")...)...)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	waitFor(t, "launch", 15*time.Second, func() bool { return len(e.events("launch")) == 1 })
	time.Sleep(5 * time.Second)
	e.setAvail(3500) // below FLOOR (4096), above HARD: freeze, not an emergency
	waitFor(t, "runaway", 60*time.Second, func() bool { return len(e.events("runaway")) > 0 })
	if runtime.GOOS == "windows" { // no freezing (spec-ramd-go §2.4): flagged and the owner told, nothing frozen
		b, _ := os.ReadFile(filepath.Join(e.dir, "state", "events.jsonl"))
		if !strings.Contains(string(b), `"kind":"runaway"`) || strings.Contains(string(b), `"kind":"frozen"`) {
			t.Fatalf("windows runaway events: %s", b)
		}
		id := e.events("launch")[0]["job"].(string)
		e.run(nil, "stop", id)
		waitFor(t, "job end", 30*time.Second, func() bool { return len(e.events("job_end")) == 1 })
		return
	}
	waitFor(t, "freeze", 15*time.Second, func() bool {
		for _, f := range e.events("freeze") {
			if f["error"] == "" {
				return true
			}
		}
		return false
	})
	b, _ := os.ReadFile(filepath.Join(e.dir, "state", "events.jsonl"))
	if !strings.Contains(string(b), `"session":"S-e2e"`) || !strings.Contains(string(b), `"kind":"frozen"`) {
		t.Fatalf("owner not told: %s", b)
	}
	id := e.events("launch")[0]["job"].(string)
	if out, code := e.run(nil, "thaw", id); code != 0 {
		t.Fatalf("thaw: %s", out)
	}
	e.setAvail(30000)
	if out, code := e.run(nil, "stop", id); code != 0 {
		t.Fatalf("stop: %s", out)
	}
	waitFor(t, "job end", 30*time.Second, func() bool { return len(e.events("job_end")) == 1 })
}

// E7: a daemon starts on demand, and only one.
func TestE7Autostart(t *testing.T) {
	e := newEnv(t, "")
	e.vars = append(e.vars, "RAMROOM_NO_AUTOSTART=0")
	e.manualDaemon = true
	e.run(nil, "status")
	waitFor(t, "daemon.json", 10*time.Second, func() bool {
		_, err := os.Stat(filepath.Join(e.dir, "state", "daemon.json"))
		return err == nil
	})
	var ds struct{ PID int }
	b, _ := os.ReadFile(filepath.Join(e.dir, "state", "daemon.json"))
	json.Unmarshal(b, &ds)
	t.Cleanup(func() {
		p, err := os.FindProcess(ds.PID)
		if err != nil {
			return
		}
		interrupt(p)
		// wait until it has really exited, or the temp dir cannot be removed
		waitFor(t, "daemon exit", 10*time.Second, func() bool { return !alive(p) })
	})
	_, code := e.run(nil, "daemon", "--once")
	if code == 0 {
		t.Fatal("a second daemon must refuse to start")
	}
	if n := len(e.events("daemon_start")); n != 1 {
		t.Fatalf("%d daemons started", n)
	}
}

// E8: the supervisor dies; the daemon force-stops the orphaned job.
func TestE8Orphan(t *testing.T) {
	e := newEnv(t, "guarded_emergency = false\n")
	e.startDaemon()
	c := e.cmd(nil, append([]string{"run", "--label", "orph"}, hog(50, 600)...)...)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "launch", 15*time.Second, func() bool { return len(e.events("launch")) == 1 })
	c.Process.Kill()
	c.Wait()
	waitFor(t, "orphan stop", 20*time.Second, func() bool { return len(e.events("orphan_job")) == 1 })
}

// E9-lite: a detached job's end reaches its session through `ramroom watch`.
func TestE9DetachNotice(t *testing.T) {
	e := newEnv(t, "")
	e.vars = append(e.vars, "CLAUDE_CODE_SESSION_ID=S-watch")
	w := e.cmd(nil, "watch")
	pr, pw, _ := os.Pipe()
	w.Stdout = pw
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Process.Kill(); w.Wait() })
	time.Sleep(500 * time.Millisecond)
	out, code := e.run(nil, append([]string{"run", "--detach", "--label", "bg"}, hog(20, 1)...)...)
	if code != 0 || !strings.Contains(out, "background") {
		t.Fatalf("detach: %d %s", code, out)
	}
	lines := make(chan string, 10)
	go func() {
		sc := bufio.NewScanner(pr)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	select {
	case l := <-lines:
		// the id printed at --detach is the id in the notice and in the log file name
		id := strings.Fields(strings.SplitN(out, "job ", 2)[1])[0]
		if !strings.Contains(l, "[finished]") || !strings.Contains(l, "bg") || !strings.Contains(l, "job "+id) ||
			!strings.Contains(l, id+".log") {
			t.Fatalf("watch line %q", l)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("no notice")
	}
}

// E14 (spec-ramd-go §13.7): the queue lives in the daemon's memory. Kill -9
// the daemon while three jobs wait: a new daemon gets them back in the same
// order. Kill -9 one waiting client: it leaves the queue at once.
func TestE14QueueSurvivesDaemonKill(t *testing.T) {
	e := newEnv(t, "")
	e.setAvail(1000)
	var cs []*exec.Cmd
	for _, lab := range []string{"qa", "qb", "qc", "qd"} {
		c := e.cmd(nil, append([]string{"run", "--label", lab}, hog(10, 0)...)...)
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		cs = append(cs, c)
		lab := lab
		waitFor(t, lab+" queued", 10*time.Second, func() bool {
			for _, q := range e.events("queue_enter") {
				if q["label"] == lab {
					return true
				}
			}
			return false
		})
		time.Sleep(100 * time.Millisecond)
	}
	// qc's client dies: it must leave the queue
	cs[2].Process.Kill()
	cs[2].Wait()
	waitFor(t, "qc leaves", 10*time.Second, func() bool { return len(e.events("queue_leave")) == 1 })

	e.daemon.Process.Kill() // no goodbye: SIGKILL
	e.daemon.Wait()
	e.daemon = nil
	time.Sleep(time.Second)
	e.startDaemon()
	time.Sleep(2 * time.Second) // clients find the new daemon
	e.setAvail(30000)
	for i, c := range cs {
		if i == 2 {
			continue
		}
		if err := c.Wait(); err != nil {
			t.Fatalf("job %d: %v", i, err)
		}
	}
	var order []string
	for _, a := range e.events("admit") {
		id := a["job"]
		for _, q := range e.events("queue_enter") {
			if q["job"] == id {
				order = append(order, q["label"].(string))
			}
		}
	}
	if fmt.Sprint(order) != "[qa qb qd]" {
		t.Fatalf("admitted in order %v, want [qa qb qd]", order)
	}
	if n := len(e.events("queue_lost_daemon")); n < 3 {
		t.Fatalf("%d clients noticed the daemon going away, want 3", n)
	}
}

// E15 (spec-ramd-go §13.7): after 1,000 small jobs the state dir holds no
// leftovers, learned.json stops growing, and the log stays under its cap.
func TestE15NoGarbage(t *testing.T) {
	if testing.Short() {
		t.Skip("1,000 jobs")
	}
	e := newEnv(t, "log_max_mb = 1.0\n")
	jobs := make(chan int)
	var wg sync.WaitGroup
	var fails int32
	var mu sync.Mutex
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				if _, code := e.run(nil, append([]string{"run", "--label", fmt.Sprint("small", i%30)}, hog(1, 0)...)...); code != 0 {
					mu.Lock()
					fails++
					mu.Unlock()
				}
			}
		}()
	}
	var learnedAt800 int64
	for i := 0; i < 1000; i++ {
		jobs <- i
		if i == 800 { // by now every one of the 30 labels has its 20 runs
			if fi, err := os.Stat(filepath.Join(e.dir, "state", "learned.json")); err == nil {
				learnedAt800 = fi.Size()
			}
		}
	}
	close(jobs)
	wg.Wait()
	if fails > 0 {
		t.Fatalf("%d jobs failed", fails)
	}
	st := filepath.Join(e.dir, "state")
	var leftovers []string
	filepath.WalkDir(st, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.Contains(d.Name(), ".tmp") {
			leftovers = append(leftovers, p)
		}
		return nil
	})
	for _, dir := range []string{"running", "queue", "usage", "ctl", "stopped", "results"} {
		m, _ := filepath.Glob(filepath.Join(st, dir, "*"))
		leftovers = append(leftovers, m...)
	}
	if len(leftovers) > 0 {
		t.Fatalf("leftovers after 1,000 jobs: %v", leftovers)
	}
	fi, _ := os.Stat(filepath.Join(st, "learned.json"))
	if learnedAt800 == 0 || fi.Size() > learnedAt800+1024 {
		t.Fatalf("learned.json grew from %d to %d bytes with the same 30 labels", learnedAt800, fi.Size())
	}
	for _, f := range []string{"ramroom.log", "ramroom.log.1"} {
		if fi, err := os.Stat(filepath.Join(st, f)); err == nil && fi.Size() > (1<<20)+8192 {
			t.Fatalf("%s is %d bytes, cap 1 MB", f, fi.Size())
		}
	}
	if _, err := os.Stat(filepath.Join(st, "history.jsonl")); err == nil {
		t.Fatal("history.jsonl must no longer be written")
	}
	t.Logf("learned.json %d bytes", fi.Size())
}

// E16 (spec-ramd-go §12.4): an AI marks a job urgent, a person bumps
// another; admission order follows; the jumped job's session is told.
func TestE16UrgentAndBump(t *testing.T) {
	e := newEnv(t, "")
	if out, code := e.run(nil, append([]string{"run", "--urgent", " ", "--label", "x"}, hog(1, 0)...)...); code != 2 || !strings.Contains(out, "reason") {
		t.Fatalf("urgent without a reason: %d %s", code, out)
	}
	e.setAvail(1000)
	start := func(lab string, sess string, extra ...string) *exec.Cmd {
		args := append([]string{"run", "--label", lab}, extra...)
		c := e.cmd([]string{"CLAUDE_CODE_SESSION_ID=" + sess}, append(args, hog(10, 0)...)...)
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		waitFor(t, lab+" queued", 10*time.Second, func() bool {
			for _, q := range e.events("queue_enter") {
				if q["label"] == lab {
					return true
				}
			}
			return false
		})
		time.Sleep(100 * time.Millisecond)
		return c
	}
	a := start("ja", "S-a")
	b := start("jb", "S-b")
	c := start("jc", "S-c", "--urgent", "the user is waiting")
	var bid string
	for _, q := range e.events("queue_enter") {
		if q["label"] == "jb" {
			bid = q["job"].(string)
		}
	}
	if out, code := e.run(nil, "bump", bid); code != 0 || !strings.Contains(out, "jb") {
		t.Fatalf("bump: %d %s", code, out)
	}
	if _, code := e.run(nil, "bump", "nosuchjob"); code != 1 {
		t.Fatalf("bump of a job not waiting: exit %d", code)
	}
	e.setAvail(30000)
	for _, x := range []*exec.Cmd{a, b, c} {
		if err := x.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	var order []string
	for _, ad := range e.events("admit") {
		for _, q := range e.events("queue_enter") {
			if q["job"] == ad["job"] {
				order = append(order, q["label"].(string))
			}
		}
	}
	if fmt.Sprint(order) != "[jb jc ja]" {
		t.Fatalf("admitted %v, want [jb jc ja]", order)
	}
	ev, _ := os.ReadFile(filepath.Join(e.dir, "state", "events.jsonl"))
	if !strings.Contains(string(ev), `"session":"S-a"`) || !strings.Contains(string(ev), `"kind":"overtaken"`) ||
		!strings.Contains(string(ev), "the user is waiting") {
		t.Fatalf("S-a was not told it was overtaken: %s", ev)
	}
}

// E17 (spec-ramd-go §14): a person lowers a running job's reservation; the
// job waiting for that room starts; status shows reserved vs used and where
// the number came from; below current use is refused.
func TestE17ReserveByHand(t *testing.T) {
	e := newEnv(t, "")
	// 11000 free − 6G = 4856 ≥ the 4096 floor: big starts. Then a 3 GB job:
	// 11000 − (6144 − ~60 used) − 3072 < 4096 waits; with big at 2 GB it fits.
	e.setAvail(11000)
	a := e.cmd([]string{"CLAUDE_CODE_SESSION_ID=S-res"}, append([]string{"run", "--mem", "6G", "--label", "big"}, hog(60, 60)...)...)
	if err := a.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "big launched", 15*time.Second, func() bool { return len(e.events("launch")) == 1 })
	id := e.events("launch")[0]["job"].(string)
	// stop it the way a user would; killing only the supervisor leaves the job
	// running until the daemon reaps it, and Windows cannot delete its folder
	t.Cleanup(func() { e.run(nil, "stop", id); a.Wait() })
	time.Sleep(2 * time.Second) // the daemon samples its use
	out, _ := e.run(nil, "status")
	if !strings.Contains(out, "reserved 6.0G (AI said)") || !strings.Contains(out, "shrinks to") {
		t.Fatalf("status before: %s", out)
	}
	b := e.cmd(nil, append([]string{"run", "--mem", "3G", "--label", "waiting"}, hog(10, 0)...)...)
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "waiting queued", 10*time.Second, func() bool { return len(e.events("queue_wait")) > 0 })
	if out, code := e.run(nil, "reserve", id, "10M"); code != 1 || !strings.Contains(out, "below") {
		t.Fatalf("below current use must be refused: %d %s", code, out)
	}
	if out, code := e.run(nil, "reserve", id, "2G"); code != 0 || !strings.Contains(out, "by hand") || !strings.Contains(out, "lowering it") {
		t.Fatalf("reserve: %d %s", code, out)
	}
	if err := b.Wait(); err != nil {
		t.Fatalf("the waiting job should start once room was given back: %v", err)
	}
	out, _ = e.run(nil, "status")
	if !strings.Contains(out, "reserved 2.0G (by hand)") {
		t.Fatalf("status after: %s", out)
	}
	ev, _ := os.ReadFile(filepath.Join(e.dir, "state", "events.jsonl"))
	if !strings.Contains(string(ev), `"session":"S-res"`) || !strings.Contains(string(ev), `"kind":"reserve"`) {
		t.Fatalf("owner not told: %s", ev)
	}
}

// E18 (spec-ramd-go §12.5): the job's own progress shows in status; its
// output reaches the caller byte for byte (\r bars included).
func TestE18Progress(t *testing.T) {
	e := newEnv(t, "")
	// the same job straight, and through ramroom
	direct, err := exec.Command(bin, "_hog", "--mb", "1", "--hold", "2", "--progress", "4").CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	through, code := e.run(nil, append([]string{"run", "--label", "pg"}, hog(1, 2, "--progress", "4")...)...)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, through)
	}
	strip := func(s string) string { // the pid differs; ramroom's own lines are not the job's
		var keep []string
		for _, l := range strings.Split(s, "\n") {
			if strings.HasPrefix(l, "_hog pid") || strings.HasPrefix(l, "ramroom:") {
				continue
			}
			keep = append(keep, l)
		}
		return strings.Join(keep, "\n")
	}
	if strip(string(direct)) != strip(through) || !strings.Contains(through, "\r") {
		t.Fatalf("output changed:\n direct %q\nthrough %q", direct, through)
	}
	c := e.cmd(nil, append([]string{"run", "--label", "slow"}, hog(1, 40, "--progress", "8")...)...)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, l := range e.events("launch") {
			e.run(nil, "stop", l["job"].(string))
		}
		c.Wait()
	})
	var last string
	waitFor(t, "progress in status", 30*time.Second, func() bool {
		last, _ = e.run(nil, "status")
		return strings.Contains(last, "slow") && strings.Contains(last, "% (about")
	})
	t.Logf("%s", last)
}

// E19 (spec-ramd-go §12.2-12.3): coordination is off by default; with
// coord = "on" each conversation has one line, messages reach the named
// session, the limits hold.
func TestE19Coord(t *testing.T) {
	off := newEnv(t, "")
	off.startDaemon()
	if out, code := off.run(nil, "note", "hello"); code != 1 || !strings.Contains(out, "coordination is off") {
		t.Fatalf("coord off: %d %s", code, out)
	}
	e := newEnv(t, "coord = \"on\"\n")
	e.startDaemon()
	a := []string{"CLAUDE_CODE_SESSION_ID=S-aaaa", "RAMROOM_TEST_OWNER=conv-a"}
	b := []string{"CLAUDE_CODE_SESSION_ID=S-bbbb", "RAMROOM_TEST_OWNER=conv-b"}
	if out, code := e.run(a, "note", "running the five-tiger backtest"); code != 0 {
		t.Fatalf("note: %s", out)
	}
	e.run(a, "note", "backtest done, idle now") // replaces, does not add
	e.run(b, "note", "building docs")
	out, _ := e.run(nil, "status")
	if !strings.Contains(out, "backtest done, idle now") || strings.Contains(out, "five-tiger") || !strings.Contains(out, "building docs") {
		t.Fatalf("status notes: %s", out)
	}
	if out, code := e.run(b, "say", "can I go first? 2 GB, 5 minutes", "--to", "conv-a"); code != 0 {
		t.Fatalf("say: %s", out)
	}
	if out, _ := e.run(a, "inbox"); !strings.Contains(out, "conv-b → you: can I go first?") {
		t.Fatalf("inbox a: %s", out)
	}
	if out, _ := e.run(b, "inbox"); strings.Contains(out, "can I go first") {
		t.Fatalf("sender sees its own message: %s", out)
	}
	ev, _ := os.ReadFile(filepath.Join(e.dir, "state", "events.jsonl"))
	if !strings.Contains(string(ev), `"session":"S-aaaa"`) || !strings.Contains(string(ev), `"kind":"message"`) {
		t.Fatalf("not pushed to S-aaaa: %s", ev)
	}
	if out, code := e.run(b, "note", strings.Repeat("x", 201)); code != 1 {
		t.Fatalf("201 characters accepted: %s", out)
	}
	for i := 0; i < 9; i++ {
		e.run(b, "say", fmt.Sprint("m", i))
	}
	if out, code := e.run(b, "say", "one too many"); code != 1 || !strings.Contains(out, "an hour") {
		t.Fatalf("11th message in an hour: %d %s", code, out)
	}
}

// lockedBuf collects a running command's output safely.
type lockedBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// E20 (spec-ramd-go §16.13): the shared buffer admits a job the old sum rule
// would have kept waiting (pooled, and told so); a job that must wait sees
// the table of running jobs; an AI lowers another session's job only with a
// reason, and the waiting job then starts; in danger the pooled job is
// stopped first.
func TestE20SharedBufferTableReserve(t *testing.T) {
	e := newEnv(t, "")
	e.setAvail(30000)
	a := []string{"CLAUDE_CODE_SESSION_ID=S-a", "RAMROOM_TEST_OWNER=conv-a"}
	b := []string{"CLAUDE_CODE_SESSION_ID=S-b", "RAMROOM_TEST_OWNER=conv-b"}
	w := []string{"CLAUDE_CODE_SESSION_ID=S-w", "RAMROOM_TEST_OWNER=conv-w"}
	var procs []*exec.Cmd
	start := func(env []string, out *lockedBuf, args ...string) {
		c := e.cmd(env, args...)
		if out != nil {
			c.Stdout, c.Stderr = out, out
		}
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		procs = append(procs, c)
	}
	t.Cleanup(func() {
		for _, l := range e.events("launch") {
			e.run(nil, "stop", l["job"].(string))
		}
		for _, c := range procs {
			c.Wait()
		}
	})
	launched := func(label string) string {
		for _, r := range e.events("run_request") {
			if r["label"] != label {
				continue
			}
			for _, l := range e.events("launch") {
				if l["job"] == r["job"] {
					return l["job"].(string)
				}
			}
		}
		return ""
	}
	start(a, nil, append([]string{"run", "--mem", "4G", "--label", "big-a"}, hog(60, 90)...)...)
	start(b, nil, append([]string{"run", "--mem", "3G", "--label", "big-b"}, hog(60, 90)...)...)
	waitFor(t, "two big jobs launched", 15*time.Second, func() bool { return launched("big-a") != "" && launched("big-b") != "" })
	idA := launched("big-a")
	time.Sleep(2 * time.Second) // the daemon samples their use
	// buffer = A's ~4036 unspent; 9300 − 4036 − 1024 ≥ 4096, the old sum (~7048) would refuse
	e.setAvail(9300)
	var pooledOut lockedBuf
	start(b, &pooledOut, append([]string{"run", "--mem", "1G", "--label", "pooled"}, hog(60, 90)...)...)
	waitFor(t, "pooled job launched", 15*time.Second, func() bool { return launched("pooled") != "" })
	idP := launched("pooled")
	waitFor(t, "pooled notice", 5*time.Second, func() bool { return strings.Contains(pooledOut.String(), "shared buffer") })
	adm := e.events("admit")
	if last := adm[len(adm)-1]; last["pooled"] != true || last["buffer_mb"] == nil {
		t.Fatalf("admit log: %v", last)
	}
	// 9300 − 4036 − 2048 < 4096: waits, and is shown the table
	var waitOut lockedBuf
	start(w, &waitOut, append([]string{"run", "--mem", "2G", "--label", "waiter"}, hog(10, 0)...)...)
	waitFor(t, "wait table", 15*time.Second, func() bool { return strings.Contains(waitOut.String(), "most over-reserved first") })
	if s := waitOut.String(); !strings.Contains(s, idA) || !strings.Contains(s, "conv-a") || !strings.Contains(s, "--why") {
		t.Fatalf("table: %s", s)
	}
	// status.json is rewritten every 30 s (housekeeping)
	waitFor(t, "status --json with trend and over_reserved_mb", 40*time.Second, func() bool {
		out, _ := e.run(nil, "status", "--json")
		return strings.Contains(out, `"trend"`) && strings.Contains(out, `"over_reserved_mb"`)
	})
	if out, code := e.run(w, "reserve", idA, "1G"); code != 1 || !strings.Contains(out, "needs a reason") {
		t.Fatalf("an AI lowering another session's job without --why: %d %s", code, out)
	}
	if out, code := e.run(w, "reserve", idA, "5G", "--why", "x"); code != 1 || !strings.Contains(out, "may not raise") {
		t.Fatalf("an AI raising another session's job: %d %s", code, out)
	}
	if out, code := e.run(w, "reserve", idA, "1G", "--why", "flat at 60 MB"); code != 0 || !strings.Contains(out, "by conv-w") {
		t.Fatalf("reserve --why: %d %s", code, out)
	}
	waitFor(t, "the waiting job started and ended", 20*time.Second, func() bool {
		for _, j := range e.events("job_end") {
			for _, r := range e.events("run_request") {
				if r["job"] == j["job"] && r["label"] == "waiter" {
					return true
				}
			}
		}
		return false
	})
	if len(e.events("reserve_by_ai")) != 1 {
		t.Fatalf("reserve_by_ai: %v", e.events("reserve_by_ai"))
	}
	ev, _ := os.ReadFile(filepath.Join(e.dir, "state", "events.jsonl"))
	if !strings.Contains(string(ev), `"session":"S-a"`) || !strings.Contains(string(ev), "flat at 60 MB") {
		t.Fatalf("owner not told the reason: %s", ev)
	}
	t.Logf("pooled job's output:\n%s\nwaiting job's output:\n%s", pooledOut.String(), waitOut.String())
	// danger: the pooled job goes first
	e.setAvail(1000)
	waitFor(t, "a kill", 15*time.Second, func() bool { return len(e.events("kill")) > 0 })
	k := e.events("kill")[0]
	if k["target"] != idP || k["pooled"] != true {
		t.Fatalf("pooled job must be stopped first: %v", k)
	}
	e.setAvail(30000)
}

// E21 (front-end QA B2, N3): a --detach that queues says so, with its place
// and reason, never "started"; `ramroom status` right after shows it queued.
func TestE21DetachQueued(t *testing.T) {
	e := newEnv(t, "")
	e.vars = append(e.vars, "CLAUDE_CODE_SESSION_ID=S-detach")
	e.startDaemon()
	e.setAvail(5000) // floor 4096: a 2 GB job waits
	out, code := e.run(nil, append([]string{"run", "--detach", "--mem", "2G", "--label", "bgq"}, hog(20, 1)...)...)
	if code != 0 || !strings.Contains(out, "queued in background (#1): not enough RAM") ||
		!strings.Contains(out, "you will get a notice when it starts") || strings.Contains(out, "started") {
		t.Fatalf("detach while queued: %d %s", code, out)
	}
	id := strings.Fields(strings.SplitN(out, "job ", 2)[1])[0]
	t.Logf("queued: %s", out)
	st, _ := e.run(nil, "status", "--json")
	var s struct {
		Status struct {
			Queue []struct {
				ID string `json:"id"`
			} `json:"queue"`
		} `json:"status"`
	}
	if err := json.Unmarshal([]byte(st), &s); err != nil || len(s.Status.Queue) != 1 || s.Status.Queue[0].ID != id {
		t.Fatalf("status right after --detach must show it queued (%v): %s", err, st)
	}
	e.setAvail(30000)
	waitFor(t, "the queued job ran", 30*time.Second, func() bool { return len(e.events("job_end")) == 1 })
	ev, _ := os.ReadFile(filepath.Join(e.dir, "state", "events.jsonl"))
	if !strings.Contains(string(ev), `"kind":"started"`) {
		t.Fatalf("the started notice it promised: %s", ev)
	}
	// one that fits now says started
	out, code = e.run(nil, append([]string{"run", "--detach", "--label", "bgs"}, hog(20, 1)...)...)
	if code != 0 || !strings.Contains(out, "started in background") {
		t.Fatalf("detach that fits: %d %s", code, out)
	}
	t.Logf("fits: %s", out)
}

// E22 (front-end QA N2): a daemon whose state dir is too long for a socket
// path puts its socket in the short folder, and removes the folder when it
// stops (macOS temp dirs always take this path).
func TestE22SocketFolderRemoved(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the test stops the daemon with SIGINT; Windows can only kill it")
	}
	e := newEnv(t, "")
	long := filepath.Join(e.dir, strings.Repeat("s", 110))
	e.vars = append(e.vars, "RAMROOM_STATE_DIR="+long)
	if entries, err := os.ReadDir(socketDir()); err == nil && len(entries) > 0 {
		t.Skipf("%s holds another daemon's socket", socketDir())
	}
	d := e.cmd(nil, "daemon")
	logf, _ := os.Create(filepath.Join(e.dir, "daemon.out"))
	defer logf.Close()
	d.Stdout, d.Stderr = logf, logf
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "socket in the short folder", 10*time.Second, func() bool {
		m, _ := filepath.Glob(filepath.Join(socketDir(), "*.sock"))
		return len(m) == 1
	})
	interrupt(d.Process)
	d.Wait()
	if _, err := os.Stat(socketDir()); !os.IsNotExist(err) {
		t.Fatalf("%s is still there after the daemon stopped (%v)", socketDir(), err)
	}
	b, _ := os.ReadFile(filepath.Join(long, "ramroom.log"))
	if !strings.Contains(string(b), `"socket_dir_cleanup"`) {
		t.Fatalf("no socket_dir_cleanup in the log: %s", b)
	}
}
