// Command ramroom: several AI sessions share one machine's RAM. Big jobs queue
// until there is room; when memory runs out, things are stopped in the order
// the user chose; reaped Claude sessions can be resumed.
// Specs: docs/spec-ramd.md (logic), docs/spec-ramd-go.md (platforms, plugin).
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"github.com/mcpware/ramroom/internal/msg"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mcpware/ramroom/internal/config"
	"github.com/mcpware/ramroom/internal/daemon"
	"github.com/mcpware/ramroom/internal/events"
	"github.com/mcpware/ramroom/internal/hint"
	"github.com/mcpware/ramroom/internal/logx"
	"github.com/mcpware/ramroom/internal/plat"
	"github.com/mcpware/ramroom/internal/queue"
	"github.com/mcpware/ramroom/internal/runner"
	"github.com/mcpware/ramroom/internal/sessions"
	"github.com/mcpware/ramroom/internal/state"
)

var version = "dev"

const usage = `ramroom — share one machine's RAM between AI sessions

  ramroom run [--mem 3G] [--label NAME] [--checkpoint] [--restart] [--max-wait SEC] [--detach] [--urgent WHY] -- <cmd...>
  ramroom status [--all] [--json] [--top]      machine, jobs, queue, sessions, recent stops
  ramroom watch [--session ID]         print this session's job notices (Claude Code plugin monitor)
  ramroom stop <job-id>                ask a job to stop
  ramroom thaw <job-id>                unfreeze a job ramroom froze
  ramroom bump <job-id>                move a waiting job to the front of the queue
  ramroom unbump <job-id>              put it back in normal order (also clears an AI's --urgent)
  ramroom reserve <job-id> <size> [--why WHY]  set a running job's reservation by hand (not below what it
                                       uses now; an AI lowering another session's job must say why)
  ramroom note "<what I am doing>"     experimental (coord = "on"): this conversation's one line
  ramroom say "<message>" [--to NAME]  experimental: a short message about memory or the queue
  ramroom inbox                        experimental: messages for this conversation
  ramroom board                        print the local live Markdown board
  ramroom sessions                     Claude and eligible Codex terminals
  ramroom reap <name> [--force]        reap one idle Claude session now
  ramroom resume <name>|--all          reopen recovered sessions
  ramroom estimate --sizes 1,3,10 --full 100 -- <cmd with {n}>
  ramroom setup [--defaults | flags]   write the config file (required before first use)
  ramroom survey [--days 21] [--json]  read your recent Claude/Codex sessions and the system OOM log, suggest settings
  ramroom hint [--codex]               PreToolUse hook (reads the hook JSON on stdin; plugin and Codex)
  ramroom daemon [--dry-run|--shadow [--read-state <dir>]] [--once]
  ramroom version
`

func main() { os.Exit(realMain(os.Args[1:])) }

func self() string {
	p, err := os.Executable()
	if err != nil {
		return os.Args[0]
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// stableSelf is the path to give hooks that live outside the plugin (Codex):
// the plugin launcher's stable link or shim when it set one and it exists
// (front-end QA S2: the versioned file it points at stays behind after an
// update), else this executable.
func stableSelf() string {
	if v := os.Getenv("RAMROOM_STABLE_BIN"); v != "" {
		if _, err := os.Stat(v); err == nil {
			return v
		}
	}
	return self()
}

func load(p plat.Platform, run bool) *config.Config {
	c, err := config.LoadForSlice(func(slice string) (float64, bool) {
		if l, ok := p.(plat.WorkloadMemory); ok {
			l.SetMemoryScope(slice, run)
		}
		mi, _ := p.Memory()
		return mi.FloorBaseMB(), mi.Limited()
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "ramroom:", err)
		os.Exit(78)
	}
	msg.SetLang(c.Language)
	logx.Configure(c.LogMaxMB, c.LogDetail == "full")
	return c
}

func realMain(args []string) int {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return 2
	}
	sub, rest := args[0], args[1:]
	if sub == "_hog" {
		return hog(rest)
	}
	if sub == "version" || sub == "--version" {
		fmt.Println("ramroom", version)
		return 0
	}
	if sub == "hint" { // PreToolUse hook: before plat.New and load, which may create the state dir
		return cmdHint(rest)
	}
	if sub == "help" || sub == "-h" || sub == "--help" {
		fmt.Print(usage)
		return 0
	}
	p := plat.New()
	c := load(p, sub == "run")
	if sub == "daemon" {
		return cmdDaemon(c, p, rest)
	}
	if err := c.EnsureDirs(); err == nil {
		logx.SetFile(c.LogFile())
	}
	switch sub {
	case "run":
		return cmdRun(c, p, rest)
	case "_exec":
		return cmdExec(c, p, rest)
	case "board":
		s := state.New(c, p)
		if _, fresh := s.Daemon(); !fresh {
			fmt.Fprintln(os.Stderr, "ramroom: daemon offline or stale")
			return 1
		}
		var st daemon.Status
		if !state.ReadJSON(c.StatusFile(), &st) || float64(time.Now().Unix())-st.T > 90 {
			fmt.Fprintln(os.Stderr, "ramroom: waiting for a fresh snapshot")
			return 1
		}
		fmt.Print(daemon.Board(st, s.RecentExits()))
		return 0
	case "status":
		return cmdStatus(c, p, rest)
	case "watch":
		return cmdWatch(c, p, rest)
	case "stop", "thaw":
		return cmdStopThaw(c, p, sub, rest)
	case "bump", "unbump":
		return cmdBump(c, sub, rest)
	case "reserve":
		return cmdReserve(c, p, rest)
	case "note", "say", "inbox":
		return cmdCoord(c, p, sub, rest)
	case "sessions":
		return cmdSessions(c, p)
	case "reap":
		return cmdReap(c, p, rest)
	case "resume":
		return cmdResume(c, p, rest)
	case "estimate":
		return cmdEstimate(c, p, rest)
	case "setup":
		return cmdSetup(c, p, rest)
	case "survey":
		return cmdSurvey(c, p, rest)
	}
	fmt.Fprintf(os.Stderr, "ramroom: unknown command %q\n\n%s", sub, usage)
	return 2
}

func cmdRun(c *config.Config, p plat.Platform, args []string) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	var o runner.Options
	fs.StringVar(&o.Mem, "mem", "", "expected RAM, e.g. 800M, 3G (only used for queueing, not a limit)")
	fs.StringVar(&o.Label, "label", "", "name of this kind of job (its peak is learned)")
	fs.BoolVar(&o.Checkpoint, "checkpoint", false, "the job saves progress on SIGTERM / Ctrl+Break and can resume")
	fs.BoolVar(&o.Restart, "restart", false, "after ramroom stops it for lack of RAM, queue again automatically")
	fs.Float64Var(&o.MaxWait, "max-wait", -1, "give up after waiting this many seconds (exit 75)")
	fs.BoolVar(&o.Detach, "detach", false, "run in the background; the session is notified when it ends")
	fs.StringVar(&o.Urgent, "urgent", "", "mark this job urgent, with why; it waits ahead of normal jobs (spec-ramd-go §12.4)")
	fs.BoolVar(&o.DetachedChild, "_detached-child", false, "")
	fs.StringVar(&o.Owner, "_owner", "", "")
	fs.StringVar(&o.ID, "_id", "", "")
	fs.StringVar(&o.LogPath, "_log", "", "")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	o.Cmd = fs.Args()
	return runner.New(c, p, self()).Run(o)
}

func cmdExec(c *config.Config, p plat.Platform, args []string) int {
	if len(args) < 3 {
		return 2
	}
	var adj int
	fmt.Sscan(args[1], &adj)
	cmd := args[2:]
	if len(cmd) > 0 && cmd[0] == "--" {
		cmd = cmd[1:]
	}
	if len(cmd) == 0 {
		return 2
	}
	return runner.Exec(state.New(c, p), args[0], adj, cmd)
}

func cmdDaemon(c *config.Config, p plat.Platform, args []string) int {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	dry := fs.Bool("dry-run", false, "decide and log, never act")
	shadow := fs.Bool("shadow", false, "dry-run beside another daemon: log only, write no shared state")
	readDir := fs.String("read-state", "", "read foreign state in shadow mode")
	once := fs.Bool("once", false, "one tick")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !c.Configured && !*shadow && !*dry {
		fmt.Fprintln(os.Stderr, msg.T("ramroom: 未設定，daemon 唔開（行 `ramroom setup`）", "ramroom: not set up, so the daemon does not start (run `ramroom setup`)"))
		return runner.ExitNotConfigured
	}
	if *readDir != "" && !*shadow {
		fmt.Fprintln(os.Stderr, "ramroom: --read-state requires --shadow")
		return 2
	}
	if *shadow { // spec-ramd-go §9.3: beside the live daemon, in a log of its own
		logx.SetFile(filepath.Join(c.StateDir, "ramroom-shadow.log"))
	} else {
		logx.SetFile(c.LogFile())
	}
	d := daemon.New(c, p)
	d.DryRun = d.DryRun || *dry
	d.Shadow, d.Once, d.S.ReadDir = *shadow, *once, *readDir
	if err := d.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "ramroom:", err)
		return 1
	}
	return 0
}

func age(sec float64) string {
	if sec < 0 {
		sec = 0
	}
	switch {
	case sec < 3600:
		return fmt.Sprintf(msg.T("%.0f分", "%.0fm"), sec/60)
	case sec < 86400:
		return fmt.Sprintf(msg.T("%.1f鐘", "%.1fh"), sec/3600)
	}
	return fmt.Sprintf(msg.T("%.1f日", "%.1fd"), sec/86400)
}

func cmdStatus(c *config.Config, p plat.Platform, args []string) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "machine-readable")
	all := fs.Bool("all", false, "show all status details")
	top := fs.Bool("top", false, "list the programs using the most RAM (for setup)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	s := state.New(c, p)
	if c.Configured {
		runner.EnsureDaemon(c, p, s, self())
	}
	if *top {
		return statusTop(p)
	}
	ds, fresh := s.Daemon()
	var st daemon.Status
	state.ReadJSON(c.StatusFile(), &st)
	if *asJSON {
		b, _ := json.MarshalIndent(map[string]any{"daemon": ds, "daemon_fresh": fresh, "status": st,
			"stop_order": emergencyOrder(c), "language": c.Language,
			"configured": c.Configured, "config_file": c.ConfigFile}, "", " ")
		fmt.Println(string(b))
		return 0
	}
	mi, _ := runner.Mem(c, p)
	fmt.Printf(msg.T("RAM：可用 %.1f GB%s／總共 %.1f GB｜swap 剩 %.1f GB｜%s %.1f｜開新 job 要留 ≥%.1f GB（%s）\n", "RAM: %.1f GB free%s / %.1f GB | swap free %.1f GB | %s %.1f | new jobs keep ≥%.1f GB free (%s)\n"),
		mi.AvailMB/1024, limitText(mi.LimitMB), mi.TotalMB/1024, mi.SwapFreeMB/1024, mi.PressureName, mi.Pressure, c.FloorMB/1024, p.Name())
	if !c.Configured {
		fmt.Printf(msg.T("⚠ ramroom 未設定：%s 唔存在。行 `ramroom setup`（或者叫你個 AI 跟 ramroom skill 問你）。\n", "⚠ ramroom is not set up: %s does not exist. Run `ramroom setup` (or ask your AI to go through the ramroom skill's setup).\n"), c.ConfigFile)
	}
	switch {
	case !fresh:
		fmt.Println(msg.T("⚠ ramroom daemon 冇行緊（或者超過 10 秒冇更新）：就爆嗰陣冇人按次序停嘢。", "⚠ the ramroom daemon is not running (or silent for 10 s): nothing will stop things in order if RAM runs out."))
	case ds.Emergency:
		fmt.Println(msg.T("daemon：🔴 危險，停緊嘢", "daemon: 🔴 danger, stopping things"))
	default:
		fmt.Println(msg.T("daemon：🟢 正常", "daemon: 🟢 normal"))
	}
	jobs := s.RunningJobs()
	// Recent usage lives in the daemon's memory (spec-ramd-go §13.2); its
	// status.json has each job's reservation as the daemon sees it.
	reserved := map[string]float64{}
	if fresh {
		for _, sj := range st.Jobs {
			id, _ := sj["id"].(string)
			if r, ok := sj["reserved_mb"].(float64); ok {
				reserved[id] = r
			}
		}
	}
	fmt.Printf(msg.T("\n經 ramroom 行緊嘅 job：%d 個\n", "\njobs running through ramroom: %d\n"), len(jobs))
	now := float64(time.Now().UnixNano()) / 1e9
	if views, ok := liveJobs(c); ok { // the daemon's live view (spec-ramd-go §14.1)
		for _, v := range views {
			printJobView(v)
		}
		jobs = nil
	}
	for _, j := range jobs {
		cur, _ := s.Cur(j)
		flags := ""
		if j.Checkpoint {
			flags += "checkpoint "
		}
		if j.Restart {
			flags += "restart "
		}
		if j.Detached {
			flags += msg.T("背景 ", "background ")
		}
		fmt.Printf(msg.T("  %-10s %-22.22s %-28.28s 用緊 %6.0fMB／預留 %6.0fMB  行咗 %s %s\n", "  %-10s %-22.22s %-28.28s using %6.0f MB / reserved %6.0f MB  for %s %s\n"), j.ID, j.Owner, j.Label, cur,
			reservedOf(s, j, reserved), age(now-j.AdmittedAt), flags)
	}
	fmt.Printf(msg.T("\n排緊隊：%d 個\n", "\nqueued: %d\n"), len(st.Queue)) // the daemon's queue (spec-ramd-go §13.2)
	for i, t := range st.Queue {
		qa, _ := t["queued_at"].(float64)
		if qa == 0 {
			qa, _ = t["created"].(float64)
		}
		needMB, _ := t["need_mb"].(float64)
		fmt.Printf(msg.T("  %d. %-22.22s %-28.28s 要 %.0fMB  等咗 %s\n", "  %d. %-22.22s %-28.28s needs %.0f MB  waiting %s\n"), i+1, t["owner"], t["label"], needMB, age(now-qa))
	}
	if c.Coord { // spec-ramd-go §12.2 (experimental, opt-in: shown in compact status too, §18.7)
		if r, err := queue.Ask(c.SocketFile(), queue.Msg{Op: "notes"}); err == nil && r.OK {
			b, _ := json.Marshal(r.Data)
			var ns []daemon.Note
			json.Unmarshal(b, &ns)
			fmt.Printf(msg.T("\n各對話寫低做緊乜（測試版）：%d 個\n", "\nwhat each conversation says it is doing (experimental): %d\n"), len(ns))
			for _, n := range ns {
				stale := ""
				if n.Stale {
					stale = msg.T("（好耐冇更新）", " (not updated for a while)")
				}
				fmt.Printf("  %-22.22s %s%s\n", n.Owner, n.Text, stale)
			}
		}
	}
	for _, u := range st.Strays {
		fmt.Printf(msg.T("冇人認嘅 unit：%s 用緊 %.0fMB，預留 0MB，行咗 %s\n", "stray unit: %s using %.0f MB, reserved 0 MB, running for %s\n"), u.Unit, u.MB, age(u.StartedAge))
	}
	strays := map[string]bool{}
	for _, u := range st.Strays {
		strays[u.Unit] = true
	}
	var others []plat.SliceUnit
	for _, u := range st.SliceUnits {
		if *all && !strays[u.Unit] && !s.JobUnitPrefix(u.Unit) {
			others = append(others, u)
		}
	}
	if len(others) > 0 {
		fmt.Printf(msg.T("\n%s 入面其他 unit（唔係經 ramroom 開）：%d 個\n", "\nother units in %s (not started through ramroom): %d\n"), c.Slice, len(others))
		for _, u := range others {
			fmt.Printf("  %-50.50s %6.0fMB\n", u.Unit, u.MB)
		}
	}
	if *all && len(st.Runaway) > 0 {
		fmt.Println(msg.T("\n失控 job：", "\nrunaway jobs:"))
		for id, why := range st.Runaway {
			fmt.Printf(msg.T("  %s：%s\n", "  %s: %s\n"), id, why)
		}
	}
	r := runner.New(c, p, self())
	killed := r.T.KilledSessions(false)
	slices.Reverse(killed)
	killed = slices.DeleteFunc(killed, func(k sessions.Killed) bool { return (!*all && k.T < now-7*86400) || r.T.TranscriptUpdated(k) })
	if len(killed) > 0 || !*all {
		if *all {
			fmt.Printf(msg.T("\n被 ramroom 收咗、未救返嘅 session：%d 個（`ramroom resume <名>` 救返）\n", "\nSessions ramroom closed, not reopened yet: %d (`ramroom resume <name>` reopens)\n"), len(killed))
		} else {
			fmt.Printf(msg.T("\n最近 7 日收咗、未救返嘅 session：%d 個\n", "\nSessions closed in the last 7 days, still to reopen: %d\n"), len(killed))
			killed = killed[:min(5, len(killed))]
		}
		for _, k := range killed {
			fmt.Printf(msg.T("  %-30.30s 收咗 %s 前，原因：%.60s\n", "  %-30.30s closed %s ago: %.60s\n"), k.Name, age(now-k.T), k.Reason)
		}
	}
	if *all {
		ev := events.Since(c.EventsFile(), 0)
		ev = slices.DeleteFunc(ev, func(e events.Event) bool { return e.Session == "" })
		if len(ev) > 0 {
			fmt.Println(msg.T("\n背景 job 通知：", "\nbackground job notices:"))
			for _, e := range ev {
				fmt.Println("  " + events.Format(e))
			}
		}
	}
	recent := st.Recent
	if !*all {
		recent = slices.DeleteFunc(recent, func(a daemon.Action) bool { return a.At < now-86400 || a.Kind == "freeze" || a.DryRun || a.Error != "" })
	}
	if len(recent) > 0 {
		fmt.Println(msg.T("\n最近停過：", "\nrecently stopped:"))
		for _, a := range recent {
			dr := ""
			if a.DryRun {
				dr = msg.T("（dry-run）", " (dry-run)")
			}
			fmt.Printf("  %s %-16s %-40.40s %.50s%s\n", time.Unix(int64(a.At), 0).Format("2006-01-02 15:04:05"), a.Tier, a.Target, a.Why, dr)
		}
	}
	return 0
}

func statusTop(p plat.Platform) int {
	procs, err := p.Procs()
	if err != nil {
		fmt.Fprintln(os.Stderr, "ramroom:", err)
		return 1
	}
	by := map[string]float64{}
	n := map[string]int{}
	for _, pr := range procs {
		k := strings.TrimSuffix(strings.ToLower(pr.Name), ".exe")
		by[k] += pr.RSSMB
		n[k]++
	}
	type row struct {
		name string
		mb   float64
	}
	var rows []row
	for k, v := range by {
		rows = append(rows, row{k, v})
	}
	for i := 0; i < len(rows); i++ {
		for j := i + 1; j < len(rows); j++ {
			if rows[j].mb > rows[i].mb {
				rows[i], rows[j] = rows[j], rows[i]
			}
		}
	}
	fmt.Println(msg.T("最食 RAM 嘅程式（同名 process 加埋）：", "programs using the most RAM (processes with the same name added up):"))
	for i, r := range rows {
		if i >= 15 {
			break
		}
		fmt.Printf(msg.T("  %-30.30s %7.0f MB  (%d 個 process)\n", "  %-30.30s %7.0f MB  (%d processes)\n"), r.name, r.mb, n[r.name])
	}
	return 0
}

func cmdWatch(c *config.Config, p plat.Platform, args []string) int {
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	session := fs.String("session", "", "Claude session id (default: $CLAUDE_CODE_SESSION_ID, else the parent Claude process)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if c.Configured {
		runner.EnsureDaemon(c, p, state.New(c, p), self())
	}
	id := *session
	if id == "" {
		id = os.Getenv("CLAUDE_CODE_SESSION_ID")
	}
	if id == "" {
		procs, _ := p.Procs()
		id = runner.New(c, p, self()).T.SessionOfAncestor(procs, os.Getpid())
	}
	if id == "" {
		fmt.Fprintln(os.Stderr, msg.T("ramroom watch: 認唔到係邊個 Claude session（冇 CLAUDE_CODE_SESSION_ID，parent 都唔係 claude）", "ramroom watch: cannot tell which Claude session this is (no CLAUDE_CODE_SESSION_ID, and no claude parent process)"))
		logx.Event("watch_no_session", nil)
		return 1
	}
	logx.Event("watch_start", logx.F{"session": id})
	events.Watch(c.StateDir, c.EventsFile(), id, os.Stdout, time.Second, nil)
	return 0
}

// findJob: an exact id, or a prefix of at least 4 characters that matches
// exactly one running job (QA #13: an empty or ambiguous id must not pick one).
func findJob(s *state.Store, id string) *state.Job {
	if len(id) < 4 {
		return nil
	}
	var hit *state.Job
	for _, j := range s.RunningJobs() {
		if j.ID == id {
			return j
		}
		if strings.HasPrefix(j.ID, id) {
			if hit != nil {
				return nil
			}
			hit = j
		}
	}
	return hit
}

func cmdStopThaw(c *config.Config, p plat.Platform, sub string, args []string) int {
	if len(args) != 1 {
		fmt.Fprintf(os.Stderr, msg.T("用法：ramroom %s <job-id>\n", "usage: ramroom %s <job-id>\n"), sub)
		return 2
	}
	s := state.New(c, p)
	j := findJob(s, args[0])
	if j == nil {
		if sub == "stop" && !c.NeverStopUnits[args[0]] {
			for _, u := range s.StrayUnits(s.RunningJobs(), p.SliceUnits(c.Slice)) {
				if u.Unit != args[0] {
					continue
				}
				if err := p.StopUnit(u.Unit); err != nil {
					fmt.Fprintln(os.Stderr, err)
					return 1
				}
				logx.Event("stop_cli", logx.F{"unit": u.Unit})
				return 0
			}

		}

		fmt.Fprintf(os.Stderr, msg.T("ramroom: 搵唔到行緊嘅 job %q，或者唔止一個 job 對得上（用完整 id；`ramroom status` 睇）\n", "ramroom: no running job %q, or more than one matches (use the full id; see `ramroom status`)\n"), args[0])
		return 1
	}
	if sub == "thaw" {
		if err := p.Freeze(j.Handle, false); err != nil {
			fmt.Fprintln(os.Stderr, "ramroom:", err)
			return 1
		}
		logx.Event("thaw_cli", logx.F{"job": j.ID})
		fmt.Printf(msg.T("已解凍 %s（%s）\n", "thawed %s (%s)\n"), j.ID, j.Label)
		return 0
	}
	p.Freeze(j.Handle, false) // a frozen job cannot handle its stop signal
	s.WriteCtl(j.ID, state.Ctl{Action: "stop", Reason: msg.T("ramroom stop（人手）", "ramroom stop (by hand)")})
	if err := p.Stop(j.Handle, false); err != nil && err != plat.ErrUnsupported {
		fmt.Fprintln(os.Stderr, "ramroom:", err)
		return 1
	}
	logx.Event("stop_cli", logx.F{"job": j.ID})
	fmt.Printf(msg.T("已叫 %s（%s）停；%d 秒內未停會硬停。\n", "asked %s (%s) to stop; it is killed if still running after %d s.\n"), j.ID, j.Label, int(c.JobStopTimeout.Seconds()))
	return 0
}

func cmdSessions(c *config.Config, p plat.Platform) int {
	r := runner.New(c, p, self())
	procs, _ := p.Procs()
	ss := append(r.T.List(procs), r.T.Codex(procs)...)
	fmt.Printf(msg.T("%-28s %-6s %7s %7s %7s  可唔可以收\n", "%-28s %-6s %7s %7s %7s  may ramroom close it\n"), "session", msg.T("狀態", "status"), "idle", msg.T("冇傾", "no talk"), "RAM")
	for _, s := range ss {
		why := r.T.Reapable(s)
		ok := msg.T("✅ 可以", "✅ yes")
		if why != "" {
			ok = "— " + why
		}
		fmt.Printf("%-28.28s %-6s %7s %7s %6.0fM  %.80s\n", s.Name, s.Status, age(s.StatusAgeMin*60), age(s.TalkAgeMin*60), s.MB, ok)
	}
	return 0
}

func cmdReap(c *config.Config, p plat.Platform, args []string) int {
	fs := flag.NewFlagSet("reap", flag.ContinueOnError)
	force := fs.Bool("force", false, "reap even if it does not look idle")
	dry := fs.Bool("dry-run", false, "")
	if err := fs.Parse(reorder(args)); err != nil || fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, msg.T("用法：ramroom reap <name> [--force]", "usage: ramroom reap <name> [--force]"))
		return 2
	}
	name := fs.Arg(0)
	r := runner.New(c, p, self())
	procs, _ := p.Procs()
	for _, s := range r.T.List(procs) {
		if s.Name != name && s.PeerName != name {
			continue
		}
		why := r.T.Reapable(s)
		if why != "" && !*force {
			fmt.Fprintf(os.Stderr, msg.T("唔收：%s（真係要收就加 --force）\n", "not closing it: %s (add --force to close it anyway)\n"), why)
			return 1
		}
		by := r.T.Owner(procs, os.Getpid(), os.Getenv)
		reason := msg.T("手動 ramroom reap（by ", "ramroom reap by hand (by ") + by + msg.T("）", ")")
		if why != "" {
			reason += msg.T("（--force）", " (--force)")
		}
		if err := r.T.Reap(s, reason, *dry, false); err != nil {
			fmt.Fprintln(os.Stderr, "ramroom:", err)
			return 1
		}
		fmt.Printf(msg.T("已收 %s（pid %d）。`ramroom resume %s` 可以救返。\n", "closed %s (pid %d). `ramroom resume %s` reopens it.\n"), s.Name, s.PID, s.Name)
		return 0
	}
	fmt.Fprintf(os.Stderr, msg.T("搵唔到 session %q\n", "no session %q\n"), name)
	return 1
}

// reorder moves flags before positional args (Go's flag stops at the first positional).
func reorder(args []string) []string {
	var flags, pos []string
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			flags = append(flags, a)
		} else {
			pos = append(pos, a)
		}
	}
	return append(flags, pos...)
}

func cmdResume(c *config.Config, p plat.Platform, args []string) int {
	fs := flag.NewFlagSet("resume", flag.ContinueOnError)
	all := fs.Bool("all", false, "every reaped session")
	dry := fs.Bool("dry-run", false, "")
	if err := fs.Parse(reorder(args)); err != nil {
		return 2
	}
	if !c.Resume {
		fmt.Fprintln(os.Stderr, msg.T("ramroom: 設定入面 resume = false", "ramroom: resume = false in the settings"))
		return 1
	}
	r := runner.New(c, p, self())
	killed := r.T.KilledSessions(false)
	if !*all {
		if fs.NArg() != 1 {
			fmt.Fprintln(os.Stderr, msg.T("要講名，或者 --all", "give a name, or --all"))
			return 2
		}
		var keep = killed[:0]
		for _, k := range killed {
			if k.Name == fs.Arg(0) {
				keep = append(keep, k)
			}
		}
		killed = keep
	}
	if len(killed) == 0 {
		fmt.Fprintln(os.Stderr, msg.T("冇需要救返嘅 session。", "no session to reopen."))
		return 1
	}
	rc := 0
	for _, k := range killed {
		where, manual, err := r.T.Resume(k, *dry)
		switch {
		case *dry:
			fmt.Println(manual)
		case err != nil:
			fmt.Printf(msg.T("開唔到新視窗（%v）。自己喺終端機打：\n  %s\n", "could not open a new window (%v). Run this in a terminal:\n  %s\n"), err, manual)
			rc = 1
		default:
			fmt.Printf(msg.T("已喺 %s 救返 %s\n", "reopened in %s: %s\n"), where, k.Name)
		}
	}
	return rc
}

// reservedOf: the daemon's figure when it has one, else this process's own
// estimate (no recent-usage record here, so it falls back to the lifetime peak).
func reservedOf(s *state.Store, j *state.Job, daemonView map[string]float64) float64 {
	if r, ok := daemonView[j.ID]; ok {
		return r
	}
	return s.ReservedMB(j)
}

// cmdBump: `ramroom bump <job>` moves a waiting job to the front; `unbump`
// puts it back in normal order (spec-ramd-go §12.4). An AI asked by the user
// uses the same command.
func cmdBump(c *config.Config, sub string, args []string) int {
	if len(args) != 1 {
		fmt.Fprintf(os.Stderr, msg.T("用法：ramroom %s <job-id>\n", "usage: ramroom %s <job-id>\n"), sub)
		return 2
	}
	r, err := queue.Ask(c.SocketFile(), queue.Msg{Op: sub, ID: args[0]})
	if err != nil {
		fmt.Fprintf(os.Stderr, msg.T("ramroom：搵唔到 daemon（%v）\n", "ramroom: cannot reach the daemon (%v)\n"), err)
		return runner.ExitNoDaemon
	}
	if !r.OK {
		fmt.Fprintf(os.Stderr, "ramroom: %s\n", r.Text)
		return 1
	}
	if sub == "bump" {
		fmt.Printf(msg.T("ramroom：%s 排咗去第一位。\n", "ramroom: %s is now first in the queue.\n"), r.Text)
	} else {
		fmt.Printf(msg.T("ramroom：%s 返回普通次序。\n", "ramroom: %s is back in normal order.\n"), r.Text)
	}
	return 0
}

// liveJobs asks the daemon for its view of the running jobs.
func liveJobs(c *config.Config) ([]daemon.JobView, bool) {
	r, err := queue.Ask(c.SocketFile(), queue.Msg{Op: "jobs"})
	if err != nil || !r.OK {
		return nil, false
	}
	b, _ := json.Marshal(r.Data)
	var vs []daemon.JobView
	if json.Unmarshal(b, &vs) != nil {
		return nil, false
	}
	return vs, true
}

// limitText: "（container 上限 2.0 GB）" inside a cgroup with a memory limit
// (spec-ramd-go §16.11), else "".
func limitText(limitMB float64) string {
	if limitMB <= 0 {
		return ""
	}
	return fmt.Sprintf(msg.T("（container 上限 %.1f GB）", " (container limit %.1f GB)"), limitMB/1024)
}

func gb(mb float64) string { return fmt.Sprintf("%.1fG", mb/1024) }

// printJobView: e.g. `backtest.py  reserved 6.0G (AI said) · using 2.3G ·
// highest in 10 min 3.1G · shrinks to 4.7G in 3 min` (spec-ramd-go §14.1).
func printJobView(v daemon.JobView) {
	src := map[string]string{
		"declared":   msg.T("AI 講", "AI said"),
		"learned":    msg.T("以前 20 次", "last 20 runs"),
		"unknown":    msg.T("未知，預設", "unknown, default"),
		"oom_regrow": msg.T("俾 kernel 殺過，加大", "raised after an OOM kill"),
		"similar":    fmt.Sprintf(msg.T("參考相似工作 %s", "from similar jobs: %s"), v.NeedRef), // spec-ramd-go §16.1
		"sibling":    msg.T("同類工作而家用緊", "what a job of the same kind uses"),               // §16.2
		"variant":    msg.T("呢條指令以前用過", "this command used it before"),                    // §16.12
		"label_max":  fmt.Sprintf(msg.T("%s 以前最高，呢組參數未見過", "the most %s ever used; new arguments"), v.NeedRef),
	}[v.NeedSource]
	if v.ManualMB > 0 {
		src = msg.T("人手", "by hand")
	}
	line := fmt.Sprintf(msg.T("  %-10s %-24.24s 預留 %s（%s）· 用緊 %s · 10 分鐘內最高 %s · 行咗 %s",
		"  %-10s %-24.24s reserved %s (%s) · using %s · highest in 10 min %s · running %s"),
		v.ID, v.Label, gb(v.ReservedMB), src, gb(v.CurMB), gb(v.RecentPeakMB), age(v.RunningS))
	if v.ProgressPct > 0 { // what the job itself printed (spec-ramd-go §12.5)
		line += fmt.Sprintf(" · %.0f%%", v.ProgressPct)
		if v.RemainingS > 0 {
			line += fmt.Sprintf(msg.T("（剩大約 %s）", " (about %s left)"), age(v.RemainingS))
		}
	}
	if v.ShrinkInS > 0 && v.ShrinkToMB < v.ReservedMB {
		line += fmt.Sprintf(msg.T(" · %s 後縮到 %s", " · shrinks to %[2]s in %[1]s"), age(v.ShrinkInS), gb(v.ShrinkToMB))
	}
	fmt.Println(line)
}

// cmdReserve: `ramroom reserve <job> <size> [--why "<reason>"]` (spec-ramd-go
// §14.2, §16.13: an AI lowering another session's job must give a reason).
func cmdReserve(c *config.Config, p plat.Platform, args []string) int {
	fs := flag.NewFlagSet("reserve", flag.ContinueOnError)
	why := fs.String("why", "", "why (required when an AI lowers another session's job)")
	var pos []string
	rest := args
	for len(rest) > 0 { // flags may come after the job and size
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		rest = fs.Args()
		if len(rest) > 0 {
			pos = append(pos, rest[0])
			rest = rest[1:]
		}
	}
	if len(pos) != 2 {
		fmt.Fprintln(os.Stderr, msg.T("用法：ramroom reserve <job-id> <大細，例如 3G> [--why \"原因\"]", "usage: ramroom reserve <job-id> <size, e.g. 3G> [--why \"reason\"]"))
		return 2
	}
	procs, _ := p.Procs()
	by := daemon.ReserveBy{Owner: sessions.NewTracker(c, p).Owner(procs, os.Getpid(), os.Getenv),
		Session: firstEnv("CLAUDE_CODE_SESSION_ID", "CODEX_SESSION_ID", "CODEX_THREAD_ID"), Why: *why}
	r, err := queue.Ask(c.SocketFile(), queue.Msg{Op: "reserve", ID: pos[0], Arg: pos[1], Data: by})
	if err != nil {
		fmt.Fprintf(os.Stderr, msg.T("ramroom：搵唔到 daemon（%v）\n", "ramroom: cannot reach the daemon (%v)\n"), err)
		return runner.ExitNoDaemon
	}
	if !r.OK {
		fmt.Fprintf(os.Stderr, "ramroom: %s\n", r.Text)
		return 1
	}
	fmt.Println("ramroom:", r.Text)
	return 0
}

// cmdCoord: experimental conversation coordination (spec-ramd-go §12.2-12.3).
// Only for memory, the queue and when things finish; not a chat room.
func cmdCoord(c *config.Config, p plat.Platform, sub string, args []string) int {
	if !c.Coord {
		fmt.Fprintln(os.Stderr, msg.T("ramroom：協調功能未開（測試版，設定 coord = \"on\" 先用得）", "ramroom: coordination is off (experimental; set coord = \"on\" to use it)"))
		return 1
	}
	procs, _ := p.Procs()
	w := daemon.CoordWho{Owner: sessions.NewTracker(c, p).Owner(procs, os.Getpid(), os.Getenv), Session: os.Getenv("CLAUDE_CODE_SESSION_ID")}
	if w.Session == "" {
		w.Session = firstEnv("CODEX_SESSION_ID", "CODEX_THREAD_ID")
	}
	switch sub {
	case "note":
		if len(args) != 1 {
			fmt.Fprintln(os.Stderr, msg.T("用法：ramroom note \"做緊乜\"", "usage: ramroom note \"what this conversation is doing\""))
			return 2
		}
		w.Text = args[0]
	case "say":
		fs := flag.NewFlagSet("say", flag.ContinueOnError)
		to := fs.String("to", "", "conversation name or session id (default: everyone)")
		// flags may come after the message
		var text []string
		rest := args
		for len(rest) > 0 {
			if err := fs.Parse(rest); err != nil {
				return 2
			}
			rest = fs.Args()
			if len(rest) > 0 {
				text = append(text, rest[0])
				rest = rest[1:]
			}
		}
		if len(text) != 1 {
			fmt.Fprintln(os.Stderr, msg.T("用法：ramroom say \"訊息\" [--to 對話]", "usage: ramroom say \"message\" [--to NAME]"))
			return 2
		}
		w.Text, w.To = text[0], *to
	}
	r, err := queue.Ask(c.SocketFile(), queue.Msg{Op: sub, Data: w})
	if err != nil {
		fmt.Fprintf(os.Stderr, msg.T("ramroom：搵唔到 daemon（%v）\n", "ramroom: cannot reach the daemon (%v)\n"), err)
		return runner.ExitNoDaemon
	}
	if !r.OK {
		fmt.Fprintln(os.Stderr, "ramroom:", r.Text)
		return 1
	}
	if sub != "inbox" {
		fmt.Println("ramroom:", r.Text)
		return 0
	}
	b, _ := json.Marshal(r.Data)
	var ms []daemon.CoordMsg
	json.Unmarshal(b, &ms)
	if len(ms) == 0 {
		fmt.Println(msg.T("冇訊息。", "no messages."))
	}
	for _, m := range ms {
		to := msg.T("所有人", "everyone")
		if m.To != "" {
			to = msg.T("你", "you")
		}
		fmt.Printf("%s  %s → %s: %s\n", time.Unix(int64(m.T), 0).Format("15:04"), m.From, to, m.Text)
	}
	return 0
}

func firstEnv(names ...string) string {
	for _, n := range names {
		if v := os.Getenv(n); v != "" {
			return v
		}
	}
	return ""
}

// cmdHint is the PreToolUse hook (spec-ramd-go §16.5-16.7): reads files the
// daemon wrote, answers on stdout, always exits 0 so a broken hook never
// blocks a tool call.
func cmdHint(args []string) int {
	codex := len(args) > 0 && args[0] == "--codex"
	in, _ := io.ReadAll(io.LimitReader(os.Stdin, 8<<20))
	c, err := config.LoadLimited(hint.Base(config.DefaultStateDir()))
	if err != nil {
		fmt.Fprintln(os.Stderr, "ramroom hint:", err)
		return 0
	}
	msg.SetLang(c.Language)
	os.Stdout.Write(hint.Run(c, in, hint.Options{Codex: codex, Self: stableSelf(), JobID: os.Getenv("RAMROOM_JOB_ID")}))
	return 0
}
