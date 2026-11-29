//go:build linux

package plat

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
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
	l := &linux{cgRoot: root, cgSelf: self}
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
