package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// session_idle_min sets both session thresholds (spec-ramd-go §6.5); below 5 is refused.
func TestSessionIdleMin(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "config.toml")
	t.Setenv("RAMROOM_CONFIG", f)
	t.Setenv("RAMROOM_STATE_DIR", dir)
	c, err := Load(30720)
	if err != nil || c.SessionIdleMin != 65 || c.SessionTalkMin != 65 {
		t.Fatalf("default: %v %v %v", err, c.SessionIdleMin, c.SessionTalkMin)
	}
	os.WriteFile(f, []byte("session_idle_min = 90\n"), 0o600)
	c, err = Load(30720)
	if err != nil || c.SessionIdleMin != 90 || c.SessionTalkMin != 90 {
		t.Fatalf("90: %v %v %v", err, c.SessionIdleMin, c.SessionTalkMin)
	}
	os.WriteFile(f, []byte("session_idle_min = 3\n"), 0o600)
	if _, err = Load(30720); err == nil || !strings.Contains(err.Error(), "session_idle_min") {
		t.Fatalf("3 should be refused, got %v", err)
	}
}

// A state dir too deep for a Unix socket (macOS temp dirs under long test
// names hit 104 bytes) gets a short private socket folder instead.
func TestSocketFileLongStateDir(t *testing.T) {
	fakeSocketDir(t)
	short := &Config{StateDir: shortTempDir(t)}
	if got := short.SocketFile(); got != filepath.Join(short.StateDir, "ramroom.sock") {
		t.Fatalf("short state dir moved its socket: %s", got)
	}
	if err := short.EnsureSocketDir(); err != nil {
		t.Fatal(err)
	}
	long := &Config{StateDir: filepath.Join(t.TempDir(), strings.Repeat("x", 120))}
	p := long.SocketFile()
	if len(p) >= 104 || filepath.Dir(p) == long.StateDir {
		t.Fatalf("long state dir: socket %s (%d bytes)", p, len(p))
	}
	other := &Config{StateDir: long.StateDir + "y"}
	if other.SocketFile() == p {
		t.Fatal("two state dirs share one socket")
	}
	if err := long.EnsureSocketDir(); err != nil {
		t.Fatal(err)
	}
	if err := long.EnsureSocketDir(); err != nil { // second time: folder already there
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		dir := filepath.Dir(p)
		os.Chmod(dir, 0o755)
		defer os.Chmod(dir, 0o700)
		if err := long.EnsureSocketDir(); err == nil {
			t.Fatal("a socket folder others can open was accepted")
		}
	}
}

// spec-ramd-go §16.2/§16.3 defaults and their config.toml keys.
func TestSiblingWaitAndHeadMaxWait(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "config.toml")
	t.Setenv("RAMROOM_CONFIG", f)
	t.Setenv("RAMROOM_STATE_DIR", dir)
	c, err := Load(30720)
	if err != nil || c.UnknownSiblingWaitS != 120 || c.HeadMaxWaitMin != 20 {
		t.Fatalf("defaults: %v %v %v", err, c.UnknownSiblingWaitS, c.HeadMaxWaitMin)
	}
	os.WriteFile(f, []byte("unknown_sibling_wait_s = 60\nhead_max_wait_min = 30\n"), 0o600)
	c, err = Load(30720)
	if err != nil || c.UnknownSiblingWaitS != 60 || c.HeadMaxWaitMin != 30 {
		t.Fatalf("set: %v %v %v", err, c.UnknownSiblingWaitS, c.HeadMaxWaitMin)
	}
	os.WriteFile(f, []byte("head_max_wait_min = -1\n"), 0o600)
	if _, err = Load(30720); err == nil || !strings.Contains(err.Error(), "head_max_wait_min") {
		t.Fatalf("negative should be refused, got %v", err)
	}
}

// fakeSocketDir points the short socket folder at a temp path for one test.
func fakeSocketDir(t *testing.T) string {
	dir := filepath.Join(shortTempDir(t), "ramroom-test")
	old := socketDirFn
	socketDirFn = func() string { return dir }
	t.Cleanup(func() { socketDirFn = old })
	return dir
}

// shortTempDir is a temp folder short enough for a Unix socket path. t.TempDir
// sits under $TMPDIR, which on macOS (/var/folders/...) plus the test name
// already passes the 104-byte limit, so Unix uses /tmp and Windows %TEMP% directly.
func shortTempDir(t *testing.T) string {
	base := "/tmp"
	if runtime.GOOS == "windows" { // t.TempDir under %TEMP% plus the test name passes 104 bytes too
		base = os.TempDir()
	}
	dir, err := os.MkdirTemp(base, "rr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// Front-end QA N2: a stopping daemon removes the short socket folder when it
// is empty; another daemon's socket keeps it; a socket in the state dir
// never removes anything.
func TestRemoveSocketDir(t *testing.T) {
	dir := fakeSocketDir(t)
	long := &Config{StateDir: filepath.Join(t.TempDir(), strings.Repeat("x", 120))}
	if err := long.EnsureSocketDir(); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "other.sock")
	os.WriteFile(other, nil, 0o600)
	if long.RemoveSocketDir() {
		t.Fatal("another daemon's socket keeps the folder")
	}
	os.Remove(other)
	if !long.RemoveSocketDir() {
		t.Fatal("empty folder must go")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("folder still there: %v", err)
	}
	short := &Config{StateDir: shortTempDir(t)}
	if short.RemoveSocketDir() {
		t.Fatal("socket in the state dir: nothing to remove")
	}
	if _, err := os.Stat(short.StateDir); err != nil {
		t.Fatal("the state dir must stay")
	}
}

func TestSliceBudgetRespectsExplicitThresholds(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv("RAMROOM_CONFIG", file)
	if err := os.WriteFile(file, []byte("slice='agents.slice'\nhard_mb=180\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadForSlice(func(slice string) (float64, bool) {
		if slice != "agents.slice" {
			t.Fatalf("budget requested for %q", slice)
		}
		return 2048, true
	})
	if err != nil {
		t.Fatal(err)
	}
	if c.FloorMB != 273 || c.HardMB != 180 || c.UnknownNeedMB != 512 {
		t.Fatalf("startup floor/hard/unknown %v/%v/%v", c.FloorMB, c.HardMB, c.UnknownNeedMB)
	}
	if floor, hard := c.Thresholds(1024); floor != 256 || hard != 180 {
		t.Fatalf("request floor/hard %v/%v", floor, hard)
	}
}
