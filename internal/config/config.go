// Package config holds every tunable of ramroom. Each default traces to a row of
// docs/spec-ramd.md §2 (logic) or docs/spec-ramd-go.md (platform, defaults, setup).
//
// Values come from three layers, later wins: built-in defaults, the user's
// config.toml (written by `ramroom setup`), and RAMROOM_* environment variables
// (tests only; never set in production).
package config

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// StopFirst is one program the user registered to be stopped before anything
// else when memory runs out (spec-ramd-go §4 step 1, §6 stop_first).
type StopFirst struct {
	Name    string `toml:"name"`
	Unit    string `toml:"unit,omitempty"`    // Linux systemd user unit
	Process string `toml:"process,omitempty"` // process name (basename of the executable)
	// Args: the main process's command line must contain this text, e.g.
	// "--remote-debugging-port" for a browser an AI drives (spec-ramd-go §6.6).
	Args string `toml:"args,omitempty"`
	// Browser: the program name must look like a browser (IsBrowserName), so a
	// non-browser app with a debugging flag is not taken for one (§6.6).
	Browser      bool   `toml:"browser,omitempty"`
	When         string `toml:"when"` // "danger" or "queue" (= danger and a starving queue)
	LastUsedFile string `toml:"last_used_file,omitempty"`
	// ProtectUntilFile holds epoch seconds; until then this program is never
	// stopped, not even in an emergency (spec-ramd-go §4).
	ProtectUntilFile string `toml:"protect_until_file,omitempty"`
}

// browserNames: parts of a program name that mark a browser (spec-ramd-go §6.6).
var browserNames = []string{"chrom", "msedge", "edge", "firefox", "brave", "headless"}

// IsBrowserName: name (any case, with or without .exe) looks like a browser.
func IsBrowserName(name string) bool {
	n := strings.ToLower(name)
	for _, b := range browserNames {
		if strings.Contains(n, b) {
			return true
		}
	}
	return false
}

// DefaultStopFirst is what `ramroom setup` registers unless told otherwise
// (spec-ramd-go §6.6): browsers an AI drives, stopped first when
// RAM is short. Browsers a person opened carry none of these flags.
func DefaultStopFirst() StopFirst {
	return StopFirst{Name: "AI-driven browsers", Args: "--remote-debugging-port|--remote-debugging-pipe|--enable-automation",
		Browser: true, When: "queue"}
}

// File is what config.toml holds. Zero values mean "use the default".
type File struct {
	BackgroundCPU          float64     `toml:"background_cpu_psi"`
	BackgroundDisk         float64     `toml:"background_free_mb"`
	FloorMB                *float64    `toml:"floor_mb"`
	HardMB                 *float64    `toml:"hard_mb"`
	Slice                  string      `toml:"slice"`
	SliceBudgetMB          *float64    `toml:"slice_budget_mb"`
	DailyDirs              []string    `toml:"daily_dirs"`
	DailySessionNames      []string    `toml:"daily_session_names"`
	StopFirst              []StopFirst `toml:"stop_first"`
	ReapIdleClaudeSessions *bool       `toml:"reap_idle_claude_sessions"`
	Resume                 *bool       `toml:"resume"`
	ReapIdleCodex          bool        `toml:"reap_idle_codex"`
	GuardedEmergency       *bool       `toml:"guarded_emergency"`
	RunawayAction          string      `toml:"runaway_action"` // "observe" or "act"
	Language               string      `toml:"language"`       // "en" or "yue"
	Service                *bool       `toml:"service"`
	HookFile                           // hint, auto_queue (spec-ramd-go §16.5-16.7; hooks.go)
	NeverStopUnits         []string    `toml:"never_stop_units"`
	// SessionIdleMin: minutes idle and without talk before a Claude session may be
	// closed (both thresholds; spec-ramd-go §6.5). Suggested by `ramroom survey`.
	SessionIdleMin *float64 `toml:"session_idle_min"`
	// LogDetail: "changes" (default) logs only what changed or went wrong;
	// "full" also logs every routine step (spec-ramd-go §13.4).
	LogDetail string   `toml:"log_detail"`
	LogMaxMB  *float64 `toml:"log_max_mb"`
	// Coord: the experimental conversation coordination (spec-ramd-go §12), "off" (default) or "on".
	Coord string `toml:"coord"`
	// UnknownSiblingWaitS: seconds a never-measured job waits for a running job
	// of the same label before using that job's current use (spec-ramd-go §16.2).
	UnknownSiblingWaitS *float64 `toml:"unknown_sibling_wait_s"`
	// HeadMaxWaitMin: minutes the head of the queue may wait before nobody may
	// skip ahead of it any more (spec-ramd-go §16.3).
	HeadMaxWaitMin *float64 `toml:"head_max_wait_min"`
}

// Config is the resolved configuration every package reads.
type Config struct {
	BackgroundCPU, BackgroundDisk float64
	floorExplicit, hardExplicit   bool

	// spec-ramd §2 logic parameters (same on every platform)
	FloorMB, HardMB        float64
	PressureLimit          float64 // spec-ramd-go §2.1: PSI 10 / macOS compressor 60 / Windows commit 90
	CheckInterval          time.Duration
	Consecutive            int
	Settle                 time.Duration
	JobStopTimeout         time.Duration
	SessionIdleMin         float64
	SessionTalkMin         float64
	SessionPeerMin         float64
	QueueReapMin           float64
	SessionTermGrace       time.Duration
	HistoryN               int
	PeakPctl               float64
	UnknownNeedMB          float64
	Housekeep              time.Duration
	WaitReport             time.Duration
	OOMMaxRestarts         int
	EstimateNonlinear      float64
	BackfillMaxMB          float64
	FastLaneMaxMB          float64
	DailyLaneMaxMB         float64
	DecayAfter             time.Duration
	DecayFactor            float64
	DecayMinMB             float64
	PeakWindow             time.Duration
	UsageSample            time.Duration
	UsageStale             time.Duration
	ReleaseRestartable     bool
	QueueGraceMin          float64 // stop_first "queue" entries: started/used within this many minutes = in use
	OOMAdjStopFirst        int
	OOMAdjIdleSession      int
	OOMAdjDailyIdleSession int
	OOMAdjCheckpointJob    int
	OOMAdjJob              int
	DaemonStale            time.Duration
	RunawayWindow          time.Duration // spec-ramd-go §7
	RunawayMinGrowthMB     float64
	RunawayFillWithin      time.Duration
	TailBytes              int64
	LogDetail              string // spec-ramd-go §13.4
	LogMaxMB               float64
	StaleTmp               time.Duration // §13.5: leftover *.tmp* older than this are removed
	JobLogKeep             time.Duration // §13.5: background job logs kept this long after the job ends
	KilledKeep             int           // §13.4: entries kept in killed_sessions.jsonl
	LearnedMaxLabels       int           // §13.3
	LearnedMaxVariants     int           // spec-ramd-go §16.12: whole commands kept per label (judgment)
	Coord                  bool          // §12: experimental, off by default
	UnknownSiblingWaitS    float64       // §16.2 (toml unknown_sibling_wait_s): a new label's second job waits for the first this long
	HeadMaxWaitMin         float64       // §16.3 (toml head_max_wait_min): after the head waited this long, no more skipping ahead

	// user settings (config.toml)
	Slice                  string
	SliceBudgetMB          float64 // 0 = no slice budget
	DailyDirs              []string
	DailySessionNames      []string
	StopFirst              []StopFirst
	ReapIdleClaudeSessions bool
	Resume                 bool
	GuardedEmergency       bool
	ReapIdleCodex          bool
	RunawayAction          string
	Language               string
	Service                bool
	NeverStopUnits         map[string]bool
	HookSettings           // spec-ramd-go §16.5-16.7 (hooks.go)

	// paths
	ConfigFile        string
	StateDir          string
	ClaudeSessionsDir string
	ClaudeProjectsDir string
	CodexSessionsDir  string // `ramroom survey` (spec-ramd-go §6.5)
	Configured        bool   // config.toml exists (spec-ramd-go §6.1: unconfigured ramroom refuses to run jobs)
	TotalMB           float64
	SidecarPatterns   []string
	DryRun            bool
	NoAutostart       bool   // tests: never spawn a daemon
	TestAvailableMB   string // "N" or "@/path" (re-read every call)
	TestPressure      string
	TestOwner         string
	TestMaxNeedMB     string
}

// Paths under StateDir.
func (c *Config) QueueDir() string    { return filepath.Join(c.StateDir, "queue") }
func (c *Config) RunningDir() string  { return filepath.Join(c.StateDir, "running") }
func (c *Config) ResultDir() string   { return filepath.Join(c.StateDir, "results") }
func (c *Config) UsageDir() string    { return filepath.Join(c.StateDir, "usage") }
func (c *Config) StoppedDir() string  { return filepath.Join(c.StateDir, "stopped") }
func (c *Config) CtlDir() string      { return filepath.Join(c.StateDir, "ctl") }
func (c *Config) DaemonLock() string  { return filepath.Join(c.StateDir, "daemon.lock") }
func (c *Config) HistoryFile() string { return filepath.Join(c.StateDir, "history.jsonl") }
func (c *Config) LogFile() string     { return filepath.Join(c.StateDir, "ramroom.log") }
func (c *Config) StatusFile() string  { return filepath.Join(c.StateDir, "status.json") }
func (c *Config) DaemonFile() string  { return filepath.Join(c.StateDir, "daemon.json") }
func (c *Config) KilledFile() string  { return filepath.Join(c.StateDir, "killed_sessions.jsonl") }
func (c *Config) PendingFile() string { return filepath.Join(c.StateDir, "pending_notices.jsonl") }
func (c *Config) EventsFile() string  { return filepath.Join(c.StateDir, "events.jsonl") }
func (c *Config) JobLogDir() string   { return filepath.Join(c.StateDir, "joblogs") }
func (c *Config) FrozenFile() string  { return filepath.Join(c.StateDir, "frozen.json") }
func (c *Config) LearnedFile() string { return filepath.Join(c.StateDir, "learned.json") }

// SocketFile is in the state dir unless that path is too long for a Unix
// socket (sun_path: 104 bytes on macOS, 108 on Linux and Windows, counting
// the final NUL; a long RAMROOM_STATE_DIR or a macOS /var/folders temp dir
// reaches it). Then it is in a short private folder, the way tmux does it:
// /tmp/ramroom-<uid>/<hash of the state dir>.sock.
func (c *Config) SocketFile() string {
	p := filepath.Join(c.StateDir, "ramroom.sock")
	max := 108
	if runtime.GOOS == "darwin" || strings.HasSuffix(runtime.GOOS, "bsd") {
		max = 104
	}
	if len(p) < max {
		return p
	}
	h := sha256.Sum256([]byte(c.StateDir))
	return filepath.Join(socketDirFn(), hex.EncodeToString(h[:6])+".sock")
}

// socketDirFn is shortSocketDir; unit tests point it at a temp folder so
// they never create the real one (front-end QA N2: TestSocketFileLongStateDir
// left /tmp/ramroom-<uid> behind, and the e2e cleanup then took it as not
// its own).
var socketDirFn = shortSocketDir

// EnsureSocketDir makes the socket's folder when it is not the state dir:
// mode 0700, owned by this user, not a link, so no other user can put a
// socket there that clients would take for the daemon.
func (c *Config) EnsureSocketDir() error {
	dir := filepath.Dir(c.SocketFile())
	if dir == c.StateDir {
		return nil
	}
	if err := os.Mkdir(dir, 0o700); err != nil && !os.IsExist(err) {
		return fmt.Errorf("cannot create socket folder %s: %w", dir, err)
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() || !privateToMe(fi) {
		return fmt.Errorf("socket folder %s is not a private folder of this user (mode %v); remove it", dir, fi.Mode())
	}
	return nil
}

// RemoveSocketDir removes the socket's short folder when it is not the
// state dir and is empty (front-end QA N2: a stopped daemon removed its
// socket but left the folder). Another daemon's socket keeps it. Returns
// whether the folder is gone.
func (c *Config) RemoveSocketDir() bool {
	dir := filepath.Dir(c.SocketFile())
	if dir == c.StateDir {
		return false
	}
	err := os.Remove(dir) // fails unless empty
	_, statErr := os.Stat(dir)
	return err == nil || os.IsNotExist(statErr)
}

func (c *Config) CoordArchive() string { return filepath.Join(c.StateDir, "coord-archive.jsonl") }

// EnsureDirs creates the state tree (mode 0700 on the root).
func (c *Config) EnsureDirs() error {
	for _, d := range []string{c.StateDir, c.QueueDir(), c.RunningDir(), c.ResultDir(), c.StoppedDir(),
		c.UsageDir(), c.CtlDir(), c.JobLogDir()} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("cannot create state dir %s: %w", d, err)
		}
	}
	return os.Chmod(c.StateDir, 0o700)
}

// DefaultConfigFile is where `ramroom setup` writes (spec-ramd-go §6).
func DefaultConfigFile() string {
	if p := os.Getenv("RAMROOM_CONFIG"); p != "" {
		return p
	}
	if runtime.GOOS == "linux" {
		base := os.Getenv("XDG_CONFIG_HOME")
		if base == "" {
			base = filepath.Join(home(), ".config")
		}
		return filepath.Join(base, "ramroom", "config.toml")
	}
	d, err := os.UserConfigDir() // macOS ~/Library/Application Support, Windows %APPDATA%
	if err != nil {
		d = filepath.Join(home(), ".config")
	}
	return filepath.Join(d, "ramroom", "config.toml")
}

// DefaultStateDir is per-OS. A machine moving over from the Python ramd sets
// RAMROOM_STATE_DIR to its ~/.local/state/ramd so the learned peaks in
// history.jsonl carry over (spec-ramd-go §0).
func DefaultStateDir() string {
	if p := os.Getenv("RAMROOM_STATE_DIR"); p != "" {
		return p
	}
	switch runtime.GOOS {
	case "linux":
		base := os.Getenv("XDG_STATE_HOME")
		if base == "" {
			base = filepath.Join(home(), ".local", "state")
		}
		return filepath.Join(base, "ramroom")
	case "darwin":
		return filepath.Join(home(), "Library", "Application Support", "ramroom", "state")
	case "windows":
		if la := os.Getenv("LOCALAPPDATA"); la != "" {
			return filepath.Join(la, "ramroom")
		}
	}
	return filepath.Join(home(), ".ramroom")
}

func home() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return h
}

// ExpandHome turns a leading ~ into the home directory.
func ExpandHome(p string) string {
	if p == "~" {
		return home()
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		return filepath.Join(home(), p[2:])
	}
	return p
}

const defaultSlice = "ramroom.slice"

// defaults returns the built-in configuration for a machine with totalMB of RAM.
func defaults(totalMB float64) *Config {
	c := &Config{
		CheckInterval:          time.Second,
		Consecutive:            2,
		Settle:                 10 * time.Second,
		JobStopTimeout:         60 * time.Second,
		SessionIdleMin:         65,
		SessionTalkMin:         65,
		SessionPeerMin:         240,
		QueueReapMin:           30,
		SessionTermGrace:       15 * time.Second,
		HistoryN:               20,
		PeakPctl:               90,
		UnknownNeedMB:          1024,
		Housekeep:              30 * time.Second,
		WaitReport:             30 * time.Second,
		OOMMaxRestarts:         3,
		EstimateNonlinear:      1.5,
		BackfillMaxMB:          2048,
		FastLaneMaxMB:          256,
		DailyLaneMaxMB:         4096,
		DecayAfter:             600 * time.Second,
		DecayFactor:            1.5,
		DecayMinMB:             512,
		PeakWindow:             600 * time.Second,
		UsageSample:            10 * time.Second,
		UsageStale:             30 * time.Second,
		ReleaseRestartable:     true,
		QueueGraceMin:          10,
		OOMAdjStopFirst:        1000,
		OOMAdjIdleSession:      800,
		OOMAdjDailyIdleSession: 700,
		OOMAdjCheckpointJob:    600,
		OOMAdjJob:              500,
		DaemonStale:            10 * time.Second,
		RunawayWindow:          3 * time.Minute,
		RunawayMinGrowthMB:     1024,
		RunawayFillWithin:      10 * time.Minute,
		TailBytes:              8_000_000,
		LogDetail:              "changes",
		LogMaxMB:               5,
		StaleTmp:               time.Hour,
		JobLogKeep:             7 * 24 * time.Hour,
		KilledKeep:             200,
		LearnedMaxLabels:       500,
		LearnedMaxVariants:     50,  // spec-ramd-go §16.12, judgment
		UnknownSiblingWaitS:    120, // spec-ramd-go §16.2, judgment
		HeadMaxWaitMin:         20,  // spec-ramd-go §16.3, clearway head_max_wait
		Slice:                  defaultSlice,
		ReapIdleClaudeSessions: runtime.GOOS != "windows", // spec-ramd-go §4: Windows waits for E12
		Resume:                 true,
		RunawayAction:          "observe",
		Language:               "en",
		NeverStopUnits:         map[string]bool{"ramroom.service": true},
		TotalMB:                totalMB,
		SidecarPatterns: []string{
			"deja mcp", "deja hook", "gmail-mcp", "server-gmail", "npm exec", "npx ", "pyright",
			"langserver", "typescript-language-server", "mcp-server", "mcp_server", "clarity-mcp",
			"/node_modules/.bin/", "uvx ", "chrome-devtools-mcp",
		},
	}
	c.HookSettings = defaultHooks()
	// spec-ramd-go §2.1: the 30 GB reference machine uses 4096/2048; other machines keep the same ratio, at least 1024/512.
	c.FloorMB = scaled(totalMB, 4096, 1024)
	c.HardMB = scaled(totalMB, 2048, 512)
	switch runtime.GOOS {
	case "darwin":
		c.PressureLimit = 60
	case "windows":
		c.PressureLimit = 90
	default:
		c.PressureLimit = 10
	}
	return c
}

func scaled(totalMB, at30GB, min float64) float64 {
	if totalMB <= 0 {
		return at30GB
	}
	v := totalMB * at30GB / 30720
	if v < min {
		v = min
	}
	return float64(int(v))
}

// Load resolves defaults + config.toml + test env. totalMB is the machine's RAM.
func Load(totalMB float64) (*Config, error) { return LoadLimited(totalMB, false) }

// LoadLimited is Load inside a cgroup with a memory limit (limited = true,
// totalMB = that limit): the floor and hard line follow the limit's ratio
// with smaller minimums (256/128 MB instead of 1024/512) and a job never seen
// is guessed at min(1024, limit ÷ 4), so a 2 GB container can still start a
// 1 GB job (spec-ramd-go §16.11, follow-up of 11-28).
func LoadLimited(totalMB float64, limited bool) (*Config, error) {
	return LoadForSlice(func(string) (float64, bool) { return totalMB, limited })
}

// LoadForSlice resolves the configured job slice before computing memory-based defaults.
func LoadForSlice(memory func(slice string) (totalMB float64, limited bool)) (*Config, error) {
	file := DefaultConfigFile()
	var f File
	_, err := toml.DecodeFile(file, &f)
	configured := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("config file %s is broken: %w (fix it or run `ramroom setup` again)", file, err)
	}
	slice := f.Slice
	if slice == "" {
		slice = defaultSlice
	}
	totalMB, limited := memory(slice)
	c := defaults(totalMB)
	if limited && totalMB > 0 {
		c.FloorMB, c.HardMB = c.Thresholds(totalMB)
		c.UnknownNeedMB = math.Min(1024, math.Round(totalMB/4))
	}
	c.ConfigFile, c.Configured = file, configured
	c.StateDir = DefaultStateDir()
	c.ClaudeSessionsDir = envOr("RAMROOM_CLAUDE_SESSIONS_DIR", filepath.Join(home(), ".claude", "sessions"))
	c.ClaudeProjectsDir = envOr("RAMROOM_CLAUDE_PROJECTS_DIR", filepath.Join(home(), ".claude", "projects"))
	c.CodexSessionsDir = envOr("RAMROOM_CODEX_SESSIONS_DIR", filepath.Join(home(), ".codex", "sessions"))

	if configured {
		if err := c.apply(&f); err != nil {
			return nil, err
		}
	}
	c.applyTestEnv()
	return c, nil
}

// Thresholds keeps explicit settings when a process-group client has its own
// memory limit. A zero limit uses the daemon's normal thresholds.
func (c *Config) Thresholds(limitMB float64) (floor, hard float64) {
	floor, hard = c.FloorMB, c.HardMB
	if limitMB > 0 {
		if !c.floorExplicit {
			floor = scaled(limitMB, 4096, 256)
		}
		if !c.hardExplicit {
			hard = scaled(limitMB, 2048, 128)
		}
	}
	return
}

func (c *Config) apply(f *File) error {
	if err := c.HookSettings.apply(f.HookFile); err != nil {
		return err
	}
	if !(f.BackgroundCPU >= 0 && f.BackgroundCPU <= 100 && f.BackgroundDisk >= 0 && !math.IsInf(f.BackgroundDisk, 0)) {
		return fmt.Errorf("config: background_cpu_psi must be 0..100 and background_free_mb must be finite and nonnegative")
	}
	if runtime.GOOS != "linux" && (f.BackgroundCPU > 0 || f.BackgroundDisk > 0) {
		return fmt.Errorf("config: background CPU and disk checks require Linux")
	}
	c.BackgroundCPU, c.BackgroundDisk = f.BackgroundCPU, f.BackgroundDisk
	if f.FloorMB != nil {
		c.floorExplicit = true
		c.FloorMB = *f.FloorMB
	}
	if f.HardMB != nil {
		c.hardExplicit = true
		c.HardMB = *f.HardMB
	}
	if c.HardMB > c.FloorMB {
		return fmt.Errorf("config: hard_mb (%v) must not be larger than floor_mb (%v)", c.HardMB, c.FloorMB)
	}
	if f.Slice != "" {
		c.Slice = f.Slice
	}
	if f.SliceBudgetMB != nil {
		c.SliceBudgetMB = *f.SliceBudgetMB
	}
	for _, d := range f.DailyDirs {
		c.DailyDirs = append(c.DailyDirs, ExpandHome(d))
	}
	c.DailySessionNames = f.DailySessionNames
	for i, s := range f.StopFirst {
		if s.Name == "" || (s.Unit == "" && s.Process == "" && s.Args == "") {
			return fmt.Errorf("config: stop_first #%d needs a name and a unit, process or args", i+1)
		}
		if s.When != "danger" && s.When != "queue" {
			return fmt.Errorf("config: stop_first %q: when must be \"danger\" or \"queue\", got %q", s.Name, s.When)
		}
		s.LastUsedFile = ExpandHome(s.LastUsedFile)
		s.ProtectUntilFile = ExpandHome(s.ProtectUntilFile)
		c.StopFirst = append(c.StopFirst, s)
	}
	if f.ReapIdleClaudeSessions != nil {
		c.ReapIdleClaudeSessions = *f.ReapIdleClaudeSessions
	}
	if f.Resume != nil {
		c.Resume = *f.Resume
	}
	c.GuardedEmergency = f.GuardedEmergency == nil || *f.GuardedEmergency
	c.ReapIdleCodex = f.ReapIdleCodex
	switch f.RunawayAction {
	case "":
	case "observe", "act":
		c.RunawayAction = f.RunawayAction
	default:
		return fmt.Errorf("config: runaway_action must be \"observe\" or \"act\", got %q", f.RunawayAction)
	}
	switch f.Language {
	case "":
	case "en", "yue":
		c.Language = f.Language
	default:
		return fmt.Errorf("config: language must be \"en\" or \"yue\", got %q", f.Language)
	}
	if f.Service != nil {
		c.Service = *f.Service
	}
	if f.SessionIdleMin != nil {
		if *f.SessionIdleMin < 5 {
			return fmt.Errorf("config: session_idle_min must be at least 5, got %v", *f.SessionIdleMin)
		}
		c.SessionIdleMin, c.SessionTalkMin = *f.SessionIdleMin, *f.SessionIdleMin
	}
	for _, u := range f.NeverStopUnits {
		c.NeverStopUnits[u] = true
	}
	switch f.LogDetail {
	case "":
	case "changes", "full":
		c.LogDetail = f.LogDetail
	default:
		return fmt.Errorf("config: log_detail must be \"changes\" or \"full\", got %q", f.LogDetail)
	}
	switch f.Coord {
	case "", "off":
	case "on":
		c.Coord = true
	default:
		return fmt.Errorf("config: coord must be \"on\" or \"off\", got %q", f.Coord)
	}
	if f.UnknownSiblingWaitS != nil {
		if *f.UnknownSiblingWaitS < 0 {
			return fmt.Errorf("config: unknown_sibling_wait_s must not be negative, got %v", *f.UnknownSiblingWaitS)
		}
		c.UnknownSiblingWaitS = *f.UnknownSiblingWaitS
	}
	if f.HeadMaxWaitMin != nil {
		if *f.HeadMaxWaitMin < 0 {
			return fmt.Errorf("config: head_max_wait_min must not be negative, got %v", *f.HeadMaxWaitMin)
		}
		c.HeadMaxWaitMin = *f.HeadMaxWaitMin
	}
	if f.LogMaxMB != nil {
		if *f.LogMaxMB < 1 {
			return fmt.Errorf("config: log_max_mb must be at least 1, got %v", *f.LogMaxMB)
		}
		c.LogMaxMB = *f.LogMaxMB
	}
	return nil
}

func (c *Config) applyTestEnv() {
	if v := os.Getenv("RAMROOM_TEST_SETTLE_S"); v != "" {
		c.Settle = secs(v, c.Settle)
	}
	if v := os.Getenv("RAMROOM_TEST_QUEUE_REAP_MIN"); v != "" {
		c.QueueReapMin = num(v, c.QueueReapMin)
	}
	if v := os.Getenv("RAMROOM_TEST_HOUSEKEEP_S"); v != "" {
		c.Housekeep = secs(v, c.Housekeep)
	}
	if v := os.Getenv("RAMROOM_TEST_OOM_MAX_RESTARTS"); v != "" {
		c.OOMMaxRestarts = int(num(v, float64(c.OOMMaxRestarts)))
	}
	if v := os.Getenv("RAMROOM_TEST_USAGE_SAMPLE_S"); v != "" {
		c.UsageSample = secs(v, c.UsageSample)
	}
	if v := os.Getenv("RAMROOM_TEST_QUEUE_GRACE_MIN"); v != "" {
		c.QueueGraceMin = num(v, c.QueueGraceMin)
	}
	if v := os.Getenv("RAMROOM_TEST_JOB_STOP_TIMEOUT_S"); v != "" {
		c.JobStopTimeout = secs(v, c.JobStopTimeout)
	}
	if v := os.Getenv("RAMROOM_TEST_RUNAWAY_WINDOW_S"); v != "" {
		c.RunawayWindow = secs(v, c.RunawayWindow)
	}
	if v := os.Getenv("RAMROOM_TEST_FLOOR_MB"); v != "" {
		c.floorExplicit = true
		c.FloorMB = num(v, c.FloorMB)
	}
	if v := os.Getenv("RAMROOM_TEST_HARD_MB"); v != "" {
		c.hardExplicit = true
		c.HardMB = num(v, c.HardMB)
	}
	if v := os.Getenv("RAMROOM_TEST_RUNAWAY_MIN_GROWTH_MB"); v != "" {
		c.RunawayMinGrowthMB = num(v, c.RunawayMinGrowthMB)
	}
	if v := os.Getenv("RAMROOM_TEST_SESSION_TERM_GRACE_S"); v != "" {
		c.SessionTermGrace = secs(v, c.SessionTermGrace)
	}
	c.NoAutostart = os.Getenv("RAMROOM_NO_AUTOSTART") == "1"
	if os.Getenv("RAMROOM_TEST_CONFIGURED") == "1" {
		c.Configured = true
	}
	c.TestAvailableMB = os.Getenv("RAMROOM_TEST_AVAILABLE_MB")
	c.TestPressure = os.Getenv("RAMROOM_TEST_PRESSURE")
	c.TestOwner = os.Getenv("RAMROOM_TEST_OWNER")
	c.TestMaxNeedMB = os.Getenv("RAMROOM_TEST_MAX_NEED_MB")
	c.DryRun = os.Getenv("RAMROOM_DRY_RUN") == "1"
}

// TestValue reads a test override: a number, or "@/path" re-read on every call
// (lets a test change it live). ok=false when the override is unset.
func TestValue(raw string) (float64, bool) {
	if raw == "" {
		return 0, false
	}
	if strings.HasPrefix(raw, "@") {
		b, err := os.ReadFile(raw[1:])
		if err != nil {
			return 0, false
		}
		raw = strings.TrimSpace(string(b))
	}
	v, err := strconv.ParseFloat(raw, 64)
	return v, err == nil
}

// MaxNeedMB: spec-ramd §3b MAX_NEED_MB = total RAM − FLOOR_MB.
func (c *Config) MaxNeedMB() float64 {
	if v, ok := TestValue(c.TestMaxNeedMB); ok {
		return v
	}
	if c.TotalMB <= 0 {
		return 1e18
	}
	return c.TotalMB - c.FloorMB
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func num(s string, def float64) float64 {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return def
	}
	return v
}

func secs(s string, def time.Duration) time.Duration {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return def
	}
	return time.Duration(v * float64(time.Second))
}

// ForTest returns defaults for a 30 GB machine with state under dir, as if
// configured (logic tests, spec-ramd-go §9.1).
func ForTest(dir string) *Config {
	c := defaults(30720)
	c.StateDir = dir
	c.ConfigFile = filepath.Join(dir, "config.toml")
	c.ClaudeSessionsDir = filepath.Join(dir, "claude", "sessions")
	c.ClaudeProjectsDir = filepath.Join(dir, "claude", "projects")
	c.CodexSessionsDir = filepath.Join(dir, "codex", "sessions")
	c.Configured = true
	c.PressureLimit = 10
	c.FloorMB, c.HardMB = 4096, 2048
	c.ReapIdleClaudeSessions = true // logic tests cover it on every OS; the Windows default is decided in defaults()
	return c
}
