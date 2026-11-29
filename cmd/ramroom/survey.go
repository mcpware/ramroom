package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/mcpware/ramroom/internal/config"
	"github.com/mcpware/ramroom/internal/msg"
	"github.com/mcpware/ramroom/internal/plat"
	"github.com/mcpware/ramroom/internal/survey"
)

// cmdSurvey: spec-ramd-go §6.5. Read-only; works before setup.
func cmdSurvey(c *config.Config, p plat.Platform, args []string) int {
	fs := flag.NewFlagSet("survey", flag.ContinueOnError)
	days := fs.Int("days", 21, "how many days back to read")
	asJSON := fs.Bool("json", false, "print the full report as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *days < 1 {
		fmt.Fprintln(os.Stderr, msg.T("ramroom survey：--days 最少 1", "ramroom survey: --days must be at least 1"))
		return 2
	}
	r := survey.Run(survey.Options{Days: *days, ClaudeDir: c.ClaudeProjectsDir, CodexDir: c.CodexSessionsDir, Now: time.Now(), P: p})
	if *asJSON {
		e := json.NewEncoder(os.Stdout)
		e.SetIndent("", "  ")
		_ = e.Encode(r)
		return 0
	}
	printSurvey(r, c)
	return 0
}

func printSurvey(r *survey.Report, c *config.Config) {
	fmt.Printf(msg.T("ramroom survey：過去 %d 日（由 %s 起），用咗 %.1f 秒\n", "ramroom survey: the last %d days (since %s), took %.1f s\n"), r.Days, r.Since.Format("2006-01-02"), r.Took)
	fmt.Println(msg.T("\n讀咗：", "\nsources:"))
	for _, s := range r.Sources {
		line := fmt.Sprintf("  %-15s %-7s", s.Name, s.Status)
		if s.Files > 0 {
			line += fmt.Sprintf(msg.T(" %d 個檔、%d 行（壞 %d 行）", " %d files, %d lines (%d bad)"), s.Files, s.Lines, s.Bad)
		} else if s.Name == "system-oom-log" && s.Status == "ok" {
			line += fmt.Sprintf(msg.T(" %d 次", " %d events"), s.Lines)
		}
		if s.Error != "" {
			line += "  " + s.Error
		}
		fmt.Println(line)
	}
	fmt.Printf(msg.T("\nRAM 總量：%.0f MB\n", "\nRAM: %.0f MB\n"), r.TotalMB)
	fmt.Printf(msg.T("\n1. Session：%d 個。每 10 分鐘同時有活動嘅 session：中位數 %.0f、p90 %.0f、最多 %.0f（最多嗰日 %s：%d 個）\n",
		"\n1. Sessions: %d. Sessions active in the same 10 minutes: median %.0f, p90 %.0f, max %.0f (busiest day %s: %d)\n"),
		r.Sessions, r.Concurrent.P50, r.Concurrent.P90, r.Concurrent.Max, r.BusiestDay, r.BusiestDayMax)
	g := r.ReturnGapsMin
	fmt.Printf(msg.T("\n2. 返嚟同同一個 session 傾嘅間隔（10 分鐘至 24 小時）：%d 次，中位數 %.0f 分鐘、p75 %.0f、p90 %.0f\n",
		"\n2. Gaps before coming back to the same session (10 min to 24 h): %d, median %.0f min, p75 %.0f, p90 %.0f\n"), g.N, g.P50, g.P75, g.P90)
	if r.SuggestedIdleMin > 0 {
		fmt.Printf(msg.T("   建議 session_idle_min = %.0f（p75，夾喺 30–240；而家係 %.0f）\n", "   suggested session_idle_min = %.0f (the p75, kept within 30-240; now %.0f)\n"), r.SuggestedIdleMin, c.SessionIdleMin)
	} else {
		fmt.Printf(msg.T("   間隔太少（< 20），唔建議，用預設 %.0f\n", "   too few gaps (< 20) to suggest anything; keep the default %.0f\n"), c.SessionIdleMin)
	}
	fmt.Println(msg.T("\n3. 最多 session 嘅資料夾：", "\n3. Folders with the most sessions:"))
	for _, f := range r.Folders {
		fmt.Printf(msg.T("   %4d 個 session  %5d 句  中位長度 %5.0f 分鐘  %s\n", "   %4d sessions  %5d messages  median %5.0f min  %s\n"), f.Sessions, f.UserMessages, f.MedianSpanMin, f.Path)
	}
	fmt.Println(msg.T("\n4. 長或者有被殺跡象嘅指令（Claude Bash）：", "\n4. Long commands, or ones with signs of being killed (Claude Bash):"))
	if len(r.Commands) == 0 {
		fmt.Println(msg.T("   冇", "   none"))
	}
	for _, cm := range r.Commands {
		fmt.Printf(msg.T("   %-36.36s %5d 次  ≥2 分鐘 %4d  最長 %6.0f 秒  被殺跡象 %d\n", "   %-36.36s %5d runs  ≥2 min %4d  longest %6.0f s  kill signs %d\n"), cm.Label, cm.Runs, cm.Long, cm.LongestS, cm.KillSigns)
	}
	fmt.Printf(msg.T("\n5. 輸出有被殺跡象：%d 次\n", "\n5. Outputs with signs of a kill for lack of memory: %d\n"), r.KillSigns)
	for _, e := range r.KillExamples {
		fmt.Printf("   %s  %s  %s\n", e.T.Local().Format("2006-01-02 15:04"), e.What, e.File)
	}
	fmt.Printf(msg.T("\n6. 背景 job（Claude Bash run_in_background）：%d 次\n", "\n6. Background jobs (Claude Bash run_in_background): %d\n"), r.BackgroundRuns)
	fmt.Printf(msg.T("\n7. 系統因為冇 RAM 殺程序：全機爆 %d 次，其中被殺最多：", "\n7. The system killed programs for lack of memory: %d whole-machine kills; most killed:"), r.MachineOOM)
	if len(r.OOMByProc) == 0 {
		fmt.Print(msg.T(" 冇", " none"))
	}
	for name, n := range r.OOMByProc {
		fmt.Printf(" %s×%d", name, n)
	}
	fmt.Println()
	for _, e := range r.OOM {
		if e.Kind != "limit" {
			fmt.Printf("   %s  %-10s %s (%.0f MB)\n", e.T.Local().Format("2006-01-02 15:04:05"), e.Kind, e.Proc, e.MB)
		}
	}
	fmt.Println(msg.T("\n8. 而家最食 RAM 嘅程式：", "\n8. Programs using the most RAM now:"))
	for _, p := range r.Top {
		name, _, _ := strings.Cut(p.Name, " --") // Chromium rewrites its argv into its name
		fmt.Printf("   %7.0f MB  %s\n", p.RSSMB, name)
	}
	fmt.Println(msg.T("\n9. AI 控制緊嘅 browser（而家開住；熄咗 AI 要用會自己再開）：", "\n9. Browsers an AI is driving right now (if stopped, the AI opens them again when needed):"))
	if len(r.AgentBrowsers) == 0 {
		fmt.Println(msg.T("   冇", "   none"))
	}
	for _, b := range r.AgentBrowsers {
		fmt.Printf(msg.T("   pid %d  %s  %s  連子程序 %.0f MB  開咗 %.0f 分鐘\n      建議：%s\n", "   pid %d  %s  %s  %.0f MB with its children  running %.0f min\n      suggested: %s\n"),
			b.PID, b.Name, b.Marker, b.TreeMB, b.AgeMin, b.Suggest)
	}
}
