package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/mcpware/ramroom/internal/msg"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/mcpware/ramroom/internal/config"
	"github.com/mcpware/ramroom/internal/logx"
	"github.com/mcpware/ramroom/internal/plat"
	"github.com/mcpware/ramroom/internal/runner"
	"github.com/mcpware/ramroom/internal/state"
)

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ";") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

type triBool struct {
	set bool
	v   bool
}

func (t *triBool) String() string { return fmt.Sprint(t.v) }
func (t *triBool) Set(s string) error {
	switch strings.ToLower(s) {
	case "true", "yes", "1", "on":
		t.v = true
	case "false", "no", "0", "off":
		t.v = false
	default:
		return fmt.Errorf("want true or false, got %q", s)
	}
	t.set = true
	return nil
}
func (t *triBool) IsBoolFlag() bool { return true }

// parseStopFirst reads "name=Chrome,process=chrome,when=danger[,last_used_file=..][,unit=..]".
func parseStopFirst(s string) (config.StopFirst, error) {
	var sf config.StopFirst
	for _, kv := range strings.Split(s, ",") {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			return sf, fmt.Errorf("--stop-first %q: want key=value pairs", s)
		}
		switch strings.TrimSpace(k) {
		case "name":
			sf.Name = v
		case "process":
			sf.Process = v
		case "args":
			sf.Args = v
		case "browser":
			sf.Browser = v == "true"
		case "unit":
			sf.Unit = v
		case "when":
			sf.When = v
		case "last_used_file":
			sf.LastUsedFile = v
		case "protect_until_file":
			sf.ProtectUntilFile = v
		default:
			return sf, fmt.Errorf("--stop-first: unknown key %q", k)
		}
	}
	if sf.When == "" {
		sf.When = "danger"
	}
	if sf.Name == "" {
		sf.Name = sf.Process + sf.Unit
		if sf.Name == "" {
			sf.Name = sf.Args
		}
	}
	if sf.Process == "" && sf.Unit == "" && sf.Args == "" {
		return sf, fmt.Errorf("--stop-first %q: needs process=, unit= or args=", s)
	}
	if sf.When != "danger" && sf.When != "queue" {
		return sf, fmt.Errorf("--stop-first %q: when must be danger or queue", s)
	}
	return sf, nil
}

func bptr(b bool) *bool { return &b }

// cmdSetup: spec-ramd-go §6.1. Flags (what the AI passes after asking the
// person), --defaults, or interactive questions on a terminal.
func cmdSetup(c *config.Config, p plat.Platform, args []string) int {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	defaults := fs.Bool("defaults", false, "accept every default (scripts, Codex)")
	var stopFirst multi
	fs.Var(&stopFirst, "stop-first", `program to stop first when RAM runs out, e.g. "name=Chrome,process=chrome,when=danger" (repeatable)`)
	noStopFirst := fs.Bool("no-stop-first", false, "register no programs (clears the list)")
	var reap, service, resume, autoQueue, codexIdle triBool
	fs.Var(&codexIdle, "reap-idle-codex", "Linux: close idle local Codex terminals in detached tmux under pressure (default false)")
	fs.Var(&autoQueue, "auto-queue", "Claude Code/Codex hook: put commands that used 1 GB or more before in the queue by themselves (true/false; default false)")
	fs.Var(&reap, "reap-idle-sessions", "when RAM runs out, close the Claude session nobody talked to longest (true/false)")
	fs.Var(&service, "service", "start the daemon at login (true/false)")
	fs.Var(&resume, "resume", "allow `ramroom resume` (true/false)")
	var daily multi
	fs.Var(&daily, "daily-dir", "folder whose jobs queue first (repeatable)")
	runaway := fs.String("runaway", "", "runaway jobs: observe (log only) or act (notify, stop first)")
	language := fs.String("language", "", "language of messages: en or yue (Cantonese)")
	idleMin := fs.Float64("session-idle-min", 0, "minutes a Claude session must be idle and untalked-to before it may be closed (default 65; `ramroom survey` suggests one)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	var f config.File
	_, ferr := toml.DecodeFile(c.ConfigFile, &f)
	newFile := errors.Is(ferr, os.ErrNotExist)
	if err := ferr; err != nil && !newFile {
		fmt.Fprintf(os.Stderr, msg.T("ramroom setup: 舊設定檔讀唔到（%v）。修好或者刪咗佢先。\n", "ramroom setup: the existing config file is broken (%v). Fix or remove it first.\n"), err)
		return 78
	}
	flagsGiven := fs.NFlag() > 0
	if !flagsGiven && !*defaults {
		if fi, _ := os.Stdin.Stat(); fi == nil || fi.Mode()&os.ModeCharDevice == 0 {
			fmt.Fprintln(os.Stderr, msg.T("ramroom setup：冇終端機可以問問題。叫你個 AI 問你之後用參數行，或者用 --defaults。", "ramroom setup: no terminal to ask questions on. Have your AI ask you and pass the answers as flags, or use --defaults."))
			return 2
		}
		if rc := interactive(&f, p); rc != 0 {
			return rc
		}
	} else if newFile && !*noStopFirst && len(stopFirst) == 0 {
		// spec-ramd-go §6.6: the public default, unless the user said otherwise
		f.StopFirst = []config.StopFirst{config.DefaultStopFirst()}
	}
	if *noStopFirst {
		f.StopFirst = nil
	}
	for _, s := range stopFirst {
		sf, err := parseStopFirst(s)
		if err != nil {
			fmt.Fprintln(os.Stderr, "ramroom setup:", err)
			return 2
		}
		f.StopFirst = append(f.StopFirst, sf)
	}
	if codexIdle.set {
		f.ReapIdleCodex = codexIdle.v
	}
	if reap.set {
		f.ReapIdleClaudeSessions = bptr(reap.v)
	}
	if resume.set {
		f.Resume = bptr(resume.v)
	}
	if service.set {
		f.Service = bptr(service.v)
	}
	f.DailyDirs = append(f.DailyDirs, daily...)
	if *runaway != "" {
		if *runaway != "observe" && *runaway != "act" {
			fmt.Fprintln(os.Stderr, msg.T("ramroom setup: --runaway 要係 observe 或者 act", "ramroom setup: --runaway must be observe or act"))
			return 2
		}
		f.RunawayAction = *runaway
	}
	if *language != "" {
		f.Language = *language
	}
	if autoQueue.set { // spec-ramd-go §16.6
		f.AutoQueue = "off"
		if autoQueue.v {
			f.AutoQueue = "on"
		}
	}
	if *idleMin != 0 {
		if *idleMin < 5 {
			fmt.Fprintln(os.Stderr, msg.T("ramroom setup: --session-idle-min 最少 5", "ramroom setup: --session-idle-min must be at least 5"))
			return 2
		}
		f.SessionIdleMin = idleMin
	}
	if f.RunawayAction == "" {
		f.RunawayAction = "observe"
	}
	if err := os.MkdirAll(filepath.Dir(c.ConfigFile), 0o700); err != nil {
		fmt.Fprintln(os.Stderr, "ramroom setup:", err)
		return 1
	}
	out, err := os.Create(c.ConfigFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ramroom setup:", err)
		return 1
	}
	fmt.Fprintln(out, "# ramroom settings. Written by `ramroom setup`; edit by hand or run it again.")
	if err := toml.NewEncoder(out).Encode(f); err != nil {
		out.Close()
		fmt.Fprintln(os.Stderr, "ramroom setup:", err)
		return 1
	}
	out.Close()
	logx.Event("setup", logx.F{"config": c.ConfigFile, "stop_first": len(f.StopFirst), "service": f.Service, "session_idle_min": f.SessionIdleMin,
		"auto_queue": f.AutoQueue, "hint": f.Hint})
	mi, _ := p.Memory()
	nc, err := config.LoadLimited(mi.FloorBaseMB(), mi.Limited())
	if err != nil {
		fmt.Fprintln(os.Stderr, msg.T("ramroom setup: 寫咗但讀返出錯：", "ramroom setup: written, but reading it back failed:"), err)
		return 1
	}
	printSettings(nc)
	if f.Service != nil && *f.Service {
		if err := installService(nc); err != nil {
			fmt.Fprintln(os.Stderr, msg.T("ramroom setup: 自動開 daemon 裝唔到：", "ramroom setup: could not install the daemon autostart:"), err)
			return 1
		}
	} else {
		runner.EnsureDaemon(nc, p, state.New(nc, p), self())
	}
	return 0
}

func printSettings(c *config.Config) {
	fmt.Printf(msg.T("ramroom 設定寫咗：%s\n", "ramroom settings written: %s\n"), c.ConfigFile)
	fmt.Printf(msg.T("  開新 job 要留 %.0f MB 可用；低過 %.0f MB 即刻停嘢\n", "  new jobs start only if %.0f MB stays free; below %.0f MB ramroom stops things at once\n"), c.FloorMB, c.HardMB)
	if len(c.StopFirst) == 0 {
		fmt.Println(msg.T("  就爆時先停嘅程式：冇", "  programs to stop first when RAM runs out: none"))
	}
	for _, sf := range c.StopFirst {
		what := "process " + sf.Process
		if sf.Process == "" {
			what = "any process"
		}
		if sf.Args != "" {
			what += msg.T("，命令列有 ", ", command line containing ") + sf.Args
		}
		if sf.Unit != "" {
			what = "unit " + sf.Unit
		}
		when := msg.T("淨係就爆", "only when RAM is about to run out")
		if sf.When == "queue" {
			when = msg.T("就爆，或者有 job 排隊太耐而佢冇人用緊", "when RAM is about to run out, or a job has waited long and it is not in use")
		}
		fmt.Printf(msg.T("  就爆時先停：%s（%s；%s）\n", "  stop first: %s (%s; %s)\n"), sf.Name, what, when)
	}
	fmt.Printf(msg.T("  收最耐冇人傾嘅 idle Claude session：%v（`ramroom resume` 救返：%v）\n", "  close the idle Claude session nobody talked to longest: %v (`ramroom resume` reopens: %v)\n"), c.ReapIdleClaudeSessions, c.Resume)
	fmt.Printf(msg.T("  Claude session 要 idle 兼冇人傾 %.0f 分鐘先可以收\n", "  a Claude session may be closed after %.0f min idle with nobody talking to it\n"), c.SessionIdleMin)
	fmt.Printf(msg.T("  失控 job：%s\n", "  runaway jobs: %s\n"), c.RunawayAction)
	if len(c.DailyDirs) > 0 {
		fmt.Printf(msg.T("  日常工作資料夾：%s\n", "  everyday-work folders: %s\n"), strings.Join(c.DailyDirs, ", "))
	}
	printHooks(c)
}

// printHooks: spec-ramd-go §16.5-16.7. The Claude Code plugin ships the hook;
// Codex needs it in ~/.codex/hooks.json, which setup never edits itself: it
// prints what to add and that Codex asks to trust it in /hooks.
func printHooks(c *config.Config) {
	onoff := func(b bool) string {
		if b {
			return "on"
		}
		return "off"
	}
	fmt.Printf(msg.T("  AI 提示（記憶體緊時每條指令前講一句；就爆時唔准開 subagent）：%s\n", "  AI hint (a line before each command when memory is tight; no new subagents when it is about to run out): %s\n"), onoff(c.Hint))
	fmt.Printf(msg.T("  自動將以前用過 %.0f MB 以上嘅指令放入隊：%s\n", "  put commands that used %.0f MB or more before in the queue automatically: %s\n"), c.AutoQueueMinMB, onoff(c.AutoQueue))
	if !c.Hint && !c.AutoQueue {
		return
	}
	exe := stableSelf() // front-end QA S2: survives plugin updates
	hook := map[string]any{"hooks": map[string]any{"PreToolUse": []any{map[string]any{"matcher": "Bash|Agent",
		"hooks": []any{map[string]any{"type": "command", "command": codexHookQuote(exe) + " hint --codex", "timeout": 5}}}}}}
	b, _ := json.MarshalIndent(hook, "  ", "  ")
	fmt.Println(msg.T("  Codex：ramroom 唔會自己改 Codex 設定。想 Codex 都有呢個提示，將下面加入 ~/.codex/hooks.json（已經有就併埋 PreToolUse），再喺 Codex 打 /hooks 信任佢：",
		"  Codex: ramroom does not edit Codex settings. To get these hints in Codex too, add this to ~/.codex/hooks.json (merge into PreToolUse if the file exists), then trust it with /hooks in Codex:"))
	fmt.Println("  " + string(b))
	logx.Event("setup_codex_hook_printed", logx.F{"hint": c.Hint, "auto_queue": c.AutoQueue, "exe": exe,
		"stable": exe != self()})
}

// codexHookQuote quotes the binary path for Codex's hooks.json. Codex runs a
// hook command with $SHELL -lc on Unix and with %COMSPEC% /C (cmd.exe) on
// Windows (openai/codex codex-rs/hooks/src/engine/command_runner.rs,
// build_command and default_shell_program); cmd.exe does not treat single
// quotes as quoting, so Windows gets double quotes.
func codexHookQuote(s string) string {
	if runtime.GOOS != "windows" {
		return shellQuote(s)
	}
	if !strings.ContainsAny(s, " &|<>^()%!,;=") {
		return s
	}
	return `"` + s + `"`
}

func shellQuote(s string) string {
	if !strings.ContainsAny(s, " '\"$`\\&|;<>()*?[]#~!{}") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func ask(r *bufio.Reader, q, def string) string {
	fmt.Printf("%s [%s] ", q, def)
	line, _ := r.ReadString('\n')
	line = strings.TrimSpace(line)
	if line == "" {
		return def
	}
	return line
}

func yes(s string) bool { s = strings.ToLower(s); return s == "y" || s == "yes" || s == "true" }

func interactive(f *config.File, p plat.Platform) int {
	r := bufio.NewReader(os.Stdin)
	fmt.Println(msg.T("ramroom setup：六條問題，直接 Enter 用預設。", "ramroom setup: six questions; press Enter for the default."))
	statusTop(p)
	fmt.Println(msg.T("\n1. RAM 就爆嗰陣，有冇程式想 ramroom 停咗先？停咗嘅程式入面未儲存嘅嘢會冇咗（例如瀏覽器填緊嘅表格）。", "\n1. When RAM is about to run out, should ramroom stop some programs first? Anything unsaved in a stopped program is lost (for example a half-filled form in a browser)."))
	if yes(ask(r, msg.T("   AI 控制嘅 browser（AI 用完唔記得熄嗰啲）唔夠位就先熄？你自己開嘅 browser 唔會郁；AI 要用會自己再開 (y/n)", "   Stop browsers an AI is driving (the ones it forgot to close) first when RAM is short? Browsers you opened yourself are never touched; the AI opens one again when it needs it (y/n)"), "y")) {
		f.StopFirst = append(f.StopFirst, config.DefaultStopFirst())
	}
	for {
		name := ask(r, msg.T("   其他程式名（上面清單入面嘅名；Enter = 冇／完）", "   any other program name (as in the list above; Enter = none / done)"), "")
		if name == "" {
			break
		}
		when := ask(r, msg.T("   淨係就爆先停（danger），定排隊太耐而佢冇人用緊都可以停（queue）？", "   only when RAM is about to run out (danger), or also when a job waited long and it is not in use (queue)?"), "danger")
		f.StopFirst = append(f.StopFirst, config.StopFirst{Name: name, Process: name, When: when})
	}
	def := "y"
	if runtime.GOOS == "windows" {
		def = "n"
	}
	f.ReapIdleClaudeSessions = bptr(yes(ask(r, msg.T("2. 就爆嗰陣收最耐冇人傾嘅 idle Claude session？之後 `ramroom resume` 救返，對話唔會冇 (y/n)", "2. When RAM runs out, close the idle Claude session nobody talked to longest? `ramroom resume` reopens it with its conversation (y/n)"), def)))
	f.Service = bptr(yes(ask(r, msg.T("3. 登入時自動開 daemon？（唔開都得，用到 ramroom 會自動開）(y/n)", "3. Start the daemon at login? (Without it, the daemon starts the first time ramroom is used) (y/n)"), "n")))
	for {
		d := ask(r, msg.T("4. 有冇資料夾入面嘅 job 要排先（日常工作）？（Enter = 冇／完）", "4. A folder whose jobs should go first (everyday work)? (Enter = none / done)"), "")
		if d == "" {
			break
		}
		f.DailyDirs = append(f.DailyDirs, d)
	}
	ra := ask(r, msg.T("5. 失控 job：淨係記錄（observe），定通知＋就爆排第一個停（act）？", "5. Runaway jobs: only log them (observe), or tell the session and stop them first (act)?"), "observe")
	f.RunawayAction = ra
	// spec-ramd-go §16.6, default no
	f.AutoQueue = "off"
	if yes(ask(r, msg.T("6. AI 有時唔記得用 `ramroom run`。要唔要 ramroom 自動將以前用過 1 GB 以上嘅指令放入隊？（日常細指令唔會郁）(y/n)", "6. AIs sometimes forget `ramroom run`. Should ramroom put commands that used more than 1 GB before in the queue by itself? (small everyday commands are never touched) (y/n)"), "n")) {
		f.AutoQueue = "on"
	}
	return 0
}

const serviceMarker = "# written by ramroom setup"

func installService(c *config.Config) error {
	exe := self()
	switch runtime.GOOS {
	case "linux":
		dir := filepath.Join(config.ExpandHome("~/.config/systemd/user"))
		path := filepath.Join(dir, "ramroom.service")
		if b, err := os.ReadFile(path); err == nil && !strings.Contains(string(b), serviceMarker) {
			return fmt.Errorf(msg.T("%s 已經存在而且唔係 ramroom setup 寫嘅，唔覆蓋", "%s already exists and was not written by ramroom setup; not overwriting it"), path)
		}
		unit := fmt.Sprintf("%s\n[Unit]\nDescription=ramroom: share RAM between AI sessions\n\n[Service]\nExecStart=%s daemon\nRestart=always\nRestartSec=2\nMemoryMax=200M\n\n[Install]\nWantedBy=default.target\n", serviceMarker, exe)
		os.MkdirAll(dir, 0o755)
		if err := os.WriteFile(path, []byte(unit), 0o644); err != nil {
			return err
		}
		for _, a := range [][]string{{"daemon-reload"}, {"enable", "--now", "ramroom.service"}} {
			if out, err := exec.Command("systemctl", append([]string{"--user"}, a...)...).CombinedOutput(); err != nil {
				return fmt.Errorf("systemctl --user %s: %v: %s", strings.Join(a, " "), err, out)
			}
		}
		fmt.Println(msg.T("  已裝 systemd user service：", "  installed systemd user service:"), path)
	case "darwin":
		label := "io.github.mcpware.ramroom"
		path := config.ExpandHome("~/Library/LaunchAgents/" + label + ".plist")
		plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!-- %s -->
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>%s</string>
<key>ProgramArguments</key><array><string>%s</string><string>daemon</string></array>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><true/>
<key>ProcessType</key><string>Interactive</string>
</dict></plist>
`, serviceMarker, label, exe)
		os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(plist), 0o644); err != nil {
			return err
		}
		uid := fmt.Sprint(os.Getuid())
		exec.Command("launchctl", "bootout", "gui/"+uid+"/"+label).Run()
		if out, err := exec.Command("launchctl", "bootstrap", "gui/"+uid, path).CombinedOutput(); err != nil {
			return fmt.Errorf("launchctl bootstrap: %v: %s", err, out)
		}
		fmt.Println(msg.T("  已裝 LaunchAgent：", "  installed LaunchAgent:"), path)
	case "windows":
		tr := `"` + exe + `" daemon`
		if out, err := exec.Command("schtasks", "/Create", "/TN", "ramroom", "/TR", tr, "/SC", "ONLOGON", "/RL", "LIMITED", "/F").CombinedOutput(); err != nil {
			return fmt.Errorf("schtasks: %v: %s", err, out)
		}
		exec.Command("schtasks", "/Run", "/TN", "ramroom").Run()
		fmt.Println(msg.T("  已加工作排程器「登入時開」：ramroom", "  added Task Scheduler task \"at logon\": ramroom"))
	default:
		return errors.New(msg.T("呢個平台未支援自動開", "autostart is not supported on this platform"))
	}
	logx.Event("service_installed", logx.F{"os": runtime.GOOS, "exe": exe})
	return nil
}
