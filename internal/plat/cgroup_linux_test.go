//go:build linux

package plat

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/mcpware/ramroom/internal/logx"
)

// fakeCG builds a fake /sys/fs/cgroup tree: files maps a path relative to the
// root to its contents (spec-ramd-go §16.11 tests).
func fakeCG(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for rel, body := range files {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

const mb = 1048576

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestCgroupLimitScope(t *testing.T) {
	// a 2 GB scope inside an unlimited slice; the job's own leaf cgroup has no limit
	root := fakeCG(t, map[string]string{
		"cgroup.controllers":                         "cpu memory pids",
		"user.slice/memory.max":                      "max",
		"user.slice/memory.current":                  itoa(9000 * mb),
		"user.slice/run-x.scope/memory.max":          itoa(2048 * mb),
		"user.slice/run-x.scope/memory.current":      itoa(600 * mb),
		"user.slice/run-x.scope/leaf/memory.max":     "max",
		"user.slice/run-x.scope/leaf/memory.current": itoa(500 * mb),
	})
	cg, why := readCgroupLimit(root, []byte("0::/user.slice/run-x.scope/leaf\n"), 30720)
	if why != "" {
		t.Fatalf("why = %q", why)
	}
	if cg.RoomMB != 1448 || cg.LimitMB != 2048 || cg.Layers != 1 {
		t.Fatalf("got %+v", cg)
	}
}

func TestCgroupLimitTightestLayerWins(t *testing.T) {
	// outer 4 GB with 3.5 GB used (0.5 GB room) beats inner 2 GB with 0.2 GB used
	root := fakeCG(t, map[string]string{
		"cgroup.controllers": "memory",
		"a/memory.max":       itoa(4096 * mb),
		"a/memory.current":   itoa(3584 * mb),
		"a/b/memory.max":     itoa(2048 * mb),
		"a/b/memory.current": itoa(200 * mb),
	})
	cg, why := readCgroupLimit(root, []byte("0::/a/b\n"), 30720)
	if why != "" {
		t.Fatalf("why = %q", why)
	}
	if cg.RoomMB != 512 || cg.LimitMB != 2048 || cg.Layers != 2 {
		t.Fatalf("got %+v", cg)
	}
}

func TestCgroupLimitNamespaceRoot(t *testing.T) {
	// inside a container with its own cgroup namespace: "0::/" and the limit on the root dir
	root := fakeCG(t, map[string]string{
		"cgroup.controllers": "memory",
		"memory.max":         itoa(2048 * mb),
		"memory.current":     itoa(1024 * mb),
	})
	cg, why := readCgroupLimit(root, []byte("0::/\n"), 30720)
	if why != "" || cg.RoomMB != 1024 || cg.LimitMB != 2048 {
		t.Fatalf("got %+v why=%q", cg, why)
	}
}

func TestCgroupLimitOverFull(t *testing.T) {
	root := fakeCG(t, map[string]string{
		"cgroup.controllers": "memory",
		"s/memory.max":       itoa(1024 * mb),
		"s/memory.current":   itoa(1100 * mb),
	})
	cg, _ := readCgroupLimit(root, []byte("0::/s\n"), 30720)
	if cg.RoomMB != 0 {
		t.Fatalf("room below zero must read 0, got %+v", cg)
	}
}

func TestCgroupLimitAboveMachineIsNoLimit(t *testing.T) {
	// a memory.max above the machine's RAM still counts for room but is not "the" limit
	root := fakeCG(t, map[string]string{
		"cgroup.controllers": "memory",
		"s/memory.max":       itoa(64000 * mb),
		"s/memory.current":   itoa(1000 * mb),
	})
	cg, why := readCgroupLimit(root, []byte("0::/s\n"), 30720)
	if why != "" || cg.LimitMB != 0 || cg.RoomMB != 63000 {
		t.Fatalf("got %+v why=%q", cg, why)
	}
}

func TestCgroupLimitFallbacks(t *testing.T) {
	noLimit := fakeCG(t, map[string]string{
		"cgroup.controllers": "memory",
		"s/memory.max":       "max",
		"s/memory.current":   itoa(10 * mb),
	})
	if _, why := readCgroupLimit(noLimit, []byte("0::/s\n"), 30720); why != "no_limit" {
		t.Errorf("no limit: why = %q", why)
	}
	v1 := fakeCG(t, map[string]string{"memory/memory.limit_in_bytes": "1"})
	if _, why := readCgroupLimit(v1, []byte("0::/s\n"), 30720); why != "cgroup_v1" {
		t.Errorf("no cgroup.controllers: why = %q", why)
	}
	if _, why := readCgroupLimit(noLimit, []byte("12:memory:/user.slice\n1:name=systemd:/x\n"), 30720); why != "cgroup_v1" {
		t.Errorf("v1 /proc/self/cgroup: why = %q", why)
	}
	if _, why := readCgroupLimit(noLimit, nil, 30720); why != "unreadable" {
		t.Errorf("empty /proc/self/cgroup: why = %q", why)
	}
	noCurrent := fakeCG(t, map[string]string{
		"cgroup.controllers": "memory",
		"s/memory.max":       itoa(1024 * mb),
	})
	if _, why := readCgroupLimit(noCurrent, []byte("0::/s\n"), 30720); why != "unreadable" {
		t.Errorf("limit without memory.current: why = %q", why)
	}
}

func TestApplyCgroup(t *testing.T) {
	mi := MemInfo{TotalMB: 30720, AvailMB: 20000}
	got := applyCgroup(mi, cgroupMem{RoomMB: 1448, LimitMB: 2048, Layers: 1})
	if got.AvailMB != 1448 || got.LimitMB != 2048 || got.TotalMB != 30720 {
		t.Fatalf("limited: %+v", got)
	}
	// the machine is tighter than the cgroup: MemAvailable stays
	got = applyCgroup(MemInfo{TotalMB: 30720, AvailMB: 900}, cgroupMem{RoomMB: 1448, LimitMB: 2048, Layers: 1})
	if got.AvailMB != 900 || got.LimitMB != 2048 {
		t.Fatalf("machine tighter: %+v", got)
	}
}

func TestLinuxMemoryUsesCgroup(t *testing.T) {
	root := fakeCG(t, map[string]string{
		"cgroup.controllers": "memory",
		"s/memory.max":       itoa(2048 * mb),
		"s/memory.current":   itoa(512 * mb),
	})
	self := filepath.Join(t.TempDir(), "cgroup")
	os.WriteFile(self, []byte("0::/s\n"), 0o644)
	l := &linux{cgRoot: root, cgSelf: self, caller: true}
	got := l.withCgroup(MemInfo{TotalMB: 30720, AvailMB: 20000})
	if got.AvailMB != 1536 || got.LimitMB != 2048 || got.FloorBaseMB() != 2048 {
		t.Fatalf("limited: %+v", got)
	}
	// no limit: the reading is the same as before §16.11
	os.WriteFile(filepath.Join(root, "s/memory.max"), []byte("max\n"), 0o644)
	got = l.withCgroup(MemInfo{TotalMB: 30720, AvailMB: 20000})
	if got != (MemInfo{TotalMB: 30720, AvailMB: 20000}) || got.FloorBaseMB() != 30720 {
		t.Fatalf("unlimited: %+v", got)
	}
}

// §16.11 follow-up: memory.events oom_kill is read for process-group mode;
// unreadable or missing = not ok.
func TestReadOOMKills(t *testing.T) {
	dir := t.TempDir()
	if _, ok := readOOMKills(dir); ok {
		t.Fatal("no file must not be ok")
	}
	os.WriteFile(filepath.Join(dir, "memory.events"), []byte("low 0\nhigh 0\nmax 3\noom 2\noom_kill 2\noom_group_kill 0\n"), 0o644)
	if n, ok := readOOMKills(dir); !ok || n != 2 {
		t.Fatalf("got %d %v", n, ok)
	}
	os.WriteFile(filepath.Join(dir, "memory.events"), []byte("low 0\n"), 0o644)
	if _, ok := readOOMKills(dir); ok {
		t.Fatal("no oom_kill line must not be ok")
	}
	var _ SelfOOMCounter = (*linux)(nil)
}

func TestReadMemoryStat(t *testing.T) {
	dir := fakeCG(t, map[string]string{"memory.stat": "file 10485760\nfile_dirty 7\nshmem 0\nanon 1572864\ninactive_file 6291456\n"})
	got := readMemoryStat(dir)
	want := MemoryStat{FileMB: 10, AnonMB: 1.5, InactiveFileMB: 6}
	if got == nil || *got != want {
		t.Fatalf("readMemoryStat = %+v, want %+v", got, want)
	}
	for _, contents := range []string{"anon 0\n", "anon x\nfile 0\nshmem 0\ninactive_file 0\n"} {
		if got := readMemoryStat(fakeCG(t, map[string]string{"memory.stat": contents})); got != nil {
			t.Fatalf("invalid memory.stat %q gave %+v", contents, got)
		}
	}
}

func TestWorkloadCgroupAncestry(t *testing.T) {
	const user = "user.slice/user-1000.slice/user@1000.service"
	const daemon = user + "/app.slice/observer.service"
	const slice = user + "/batch.slice/batch-jobs.slice"
	root := fakeCG(t, map[string]string{
		"cgroup.controllers":       "memory",
		daemon + "/memory.max":     itoa(200 * mb),
		daemon + "/memory.current": itoa(3 * mb),
		slice + "/memory.max":      "max",
	})
	proc := fakeCG(t, map[string]string{"self/cgroup": "0::/" + daemon + "\n"})
	l := &linux{systemd: true, cgRoot: root, cgSelf: filepath.Join(proc, "self", "cgroup"), userCG: filepath.Join(root, user)}
	log := filepath.Join(t.TempDir(), "events")
	logx.SetFile(log)
	t.Cleanup(func() { logx.SetFile("") })
	l.SetMemoryScope("batch-jobs.slice", false)
	host := MemInfo{AvailMB: 13000, TotalMB: 30720, Pressure: .28}
	if got := l.withCgroup(host); got != host {
		t.Fatalf("200 MiB observer affected the unlimited job slice: %+v", got)
	}
	write := func(dir, name string, value int64) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, dir, name), []byte(itoa(value*mb)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(user, "memory.max", 4096)
	write(user, "memory.current", 3500)
	write(slice, "memory.max", 2048)
	write(slice, "memory.current", 512)
	for _, run := range []bool{false, true} {
		l.SetMemoryScope("batch-jobs.slice", run)
		got := l.withCgroup(host)
		if got.AvailMB != 596 || got.LimitMB != 2048 || got.ClientLimit != nil {
			t.Fatalf("systemd run=%v: %+v", run, got)
		}
	}
	events, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(events, []byte(`"event":"cgroup_none"`)) != 1 || bytes.Count(events, []byte(`"event":"cgroup_limit"`)) != 1 {
		t.Fatalf("expected one log per limit state: %s", events)
	}

}

func TestProcessGroupBudgetRefresh(t *testing.T) {
	root := fakeCG(t, map[string]string{
		"cgroup.controllers":      "memory",
		"jobs/memory.max":         itoa(2048 * mb),
		"jobs/memory.current":     itoa(600 * mb),
		"observer/memory.max":     itoa(200 * mb),
		"observer/memory.current": "0",
	})
	proc := fakeCG(t, map[string]string{"self/cgroup": "0::/jobs", "42/cgroup": "0::/jobs", "daemon/cgroup": "0::/observer"})
	host := MemInfo{TotalMB: 30720, AvailMB: 13000}
	client := &linux{cgRoot: root, cgSelf: filepath.Join(proc, "self", "cgroup"), caller: true}
	daemon := &linux{cgRoot: root, cgSelf: filepath.Join(proc, "daemon", "cgroup")}
	reported := client.withCgroup(host).ClientLimit
	if reported == nil || reported.LimitMB != 2048 || reported.RoomMB != 1448 {
		t.Fatalf("client report %+v", reported)
	}
	if got := daemon.withCgroup(host); got != host {
		t.Fatalf("daemon global budget %+v", got)
	}
	if err := os.WriteFile(filepath.Join(root, "jobs/memory.current"), []byte(itoa(1500*mb)), 0600); err != nil {
		t.Fatal(err)
	}
	if got := daemon.ClientBudget(42, 0, host.TotalMB, reported); got == nil || got.RoomMB != 548 {
		t.Fatalf("queued client after usage rose: %+v", got)
	}
	if got := daemon.ClientBudget(9999, 0, host.TotalMB, reported); got != reported {
		t.Fatalf("invisible client lost its reported budget: %+v", got)
	}
	if err := os.WriteFile(filepath.Join(root, "jobs/memory.max"), []byte("max"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := daemon.ClientBudget(42, 0, host.TotalMB, reported); got != nil {
		t.Fatalf("removed limit: %+v", got)
	}
}

func TestCgroupWorkingSetAndSliceRoom(t *testing.T) {
	dir := fakeCG(t, map[string]string{"test.slice/memory.current": "5368709120", "test.slice/memory.peak": "6442450944", "test.slice/memory.stat": "inactive_file 3221225472\nfile_dirty 1048576\nfile_writeback 2097152", "test.slice/memory.high": "8589934592"})
	l := &linux{userCG: dir, systemd: true}
	if u := cgroupUsage(filepath.Join(dir, "test.slice")); !u.WorkingSet || u.CurMB != 2048 || u.PeakMB != 0 {
		t.Fatalf("usage %+v", u)
	}
	if room, ok := l.SliceRoomMB("test.slice", 0); !ok || room != 6141 {
		t.Fatal(room, ok)
	}
}

func TestScopeChildOOM(t *testing.T) {
	dir := fakeCG(t, map[string]string{"memory.events.local": "oom_kill 0", "memory.events": "oom_kill 1"})
	if scopeOOMCount(dir, 137) != 0 || scopeOOMCount(dir, 0) != 1 {
		t.Fatal("descendant OOM classification")
	}
	os.Remove(filepath.Join(dir, "memory.events.local"))
	if scopeOOMCount(dir, 137) != 1 {
		t.Fatal("missing fallback counter")
	}
}

func TestResetFailedOnlyOwnedInvocation(t *testing.T) {
	dir := t.TempDir()
	calls := filepath.Join(dir, "reset")
	t.Setenv("RESET_TEST_CALLS", calls)
	script := "#!/bin/sh\ncase \"$2\" in\nshow) printf 'ActiveState=%s\\nInvocationID=current\\nResult=timeout\\n' \"$RESET_TEST_STATE\";;\nreset-failed) echo \"$*\" >> \"$RESET_TEST_CALLS\";;\nesac\n"
	if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	r := scopeRunning{h: Handle{Unit: "ramroom-test.scope"}}
	t.Setenv("RESET_TEST_STATE", "failed")
	r.ResetFailed("another")
	r.ResetFailed("")
	t.Setenv("RESET_TEST_STATE", "active")
	r.ResetFailed("current")
	if _, err := os.Stat(calls); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	t.Setenv("RESET_TEST_STATE", "failed")
	r.ResetFailed("current")
	if b, err := os.ReadFile(calls); err != nil || string(b) != "--user reset-failed ramroom-test.scope\n" {
		t.Fatal(string(b), err)
	}
}
