package main

import (
	"flag"
	"fmt"
	"github.com/mcpware/ramroom/internal/msg"
	"math"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"

	"github.com/mcpware/ramroom/internal/config"
	"github.com/mcpware/ramroom/internal/logx"
	"github.com/mcpware/ramroom/internal/plat"
	"github.com/mcpware/ramroom/internal/runner"
	"github.com/mcpware/ramroom/internal/state"
)

type fit struct {
	PredMB, A, B, SEarly, SLate float64
	Nonlinear                   bool
	Why, Method                 string
}

func fitLine(pts [][2]float64) (a, b float64) {
	n := float64(len(pts))
	var mx, my float64
	for _, p := range pts {
		mx += p[0]
		my += p[1]
	}
	mx, my = mx/n, my/n
	var sxx, sxy float64
	for _, p := range pts {
		sxx += (p[0] - mx) * (p[0] - mx)
		sxy += (p[0] - mx) * (p[1] - my)
	}
	if sxx != 0 {
		b = sxy / sxx
	}
	return my - b*mx, b
}

// extrapolate: spec-ramd §3c steps 3-4. pts sorted by size, at least 3.
func extrapolate(pts [][2]float64, full, nonlinearRatio float64) fit {
	sort.Slice(pts, func(i, j int) bool { return pts[i][0] < pts[j][0] })
	a, b := fitLine(pts)
	n1, p1 := pts[0][0], pts[0][1]
	n2, p2 := pts[1][0], pts[1][1]
	m1, q1 := pts[len(pts)-2][0], pts[len(pts)-2][1]
	m2, q2 := pts[len(pts)-1][0], pts[len(pts)-1][1]
	f := fit{A: a, B: b, SEarly: (p2 - p1) / (n2 - n1), SLate: (q2 - q1) / (m2 - m1)}
	if f.SEarly > 0 {
		f.Nonlinear = f.SLate > nonlinearRatio*f.SEarly
		f.Why = fmt.Sprintf(msg.T("後段斜率 %.2f ÷ 前段 %.2f = %.2f > %g", "late slope %.2f ÷ early slope %.2f = %.2f > %g"), f.SLate, f.SEarly, f.SLate/f.SEarly, nonlinearRatio)
	} else { // early points are fixed overhead + noise: judge by how much the late slope adds
		f.Nonlinear = f.SLate > 0 && f.SLate*(full-m2) > 0.10*q2
		f.Why = fmt.Sprintf(msg.T("前段斜率 ≤ 0，後段斜率推到 %g 會加 %.0fMB，> 最後峰值 10%%", "early slope ≤ 0; the late slope extended to %g adds %.0f MB, > 10%% of the last peak"), full, f.SLate*(full-m2))
	}
	if f.Nonlinear {
		f.PredMB, f.Method = q2+f.SLate*(full-m2), msg.T("最後兩點斜率（推唔準，偏保守）", "slope of the last two points (unreliable, on the high side)")
	} else {
		f.PredMB, f.Method, f.Why = a+b*full, msg.T("直線擬合", "straight-line fit"), ""
	}
	maxP := 0.0
	for _, p := range pts {
		maxP = math.Max(maxP, p[1])
	}
	f.PredMB = math.Max(f.PredMB, maxP)
	return f
}

func cmdEstimate(c *config.Config, p plat.Platform, args []string) int {
	fs := flag.NewFlagSet("estimate", flag.ContinueOnError)
	sizesArg := fs.String("sizes", "", "trial data sizes, comma separated, at least 3 (e.g. 1,3,10)")
	full := fs.Float64("full", 0, "the real data size (e.g. 100)")
	label := fs.String("label", "", "name of this kind of job")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cmd := fs.Args()
	if len(cmd) > 0 && cmd[0] == "--" {
		cmd = cmd[1:]
	}
	hasN := false
	for _, a := range cmd {
		if strings.Contains(a, "{n}") {
			hasN = true
		}
	}
	if !hasN {
		fmt.Fprintln(os.Stderr, msg.T("ramroom estimate：指令入面要有 {n}（代表數據量），例如 -- python3 job.py --limit {n}", "ramroom estimate: the command must contain {n} (the data size), e.g. -- python3 job.py --limit {n}"))
		return 2
	}
	set := map[float64]bool{}
	for _, x := range strings.Split(*sizesArg, ",") {
		v, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err != nil {
			fmt.Fprintf(os.Stderr, msg.T("ramroom estimate：--sizes 要係逗號分隔嘅數字，收到 %q\n", "ramroom estimate: --sizes must be comma-separated numbers, got %q\n"), *sizesArg)
			return 2
		}
		set[v] = true
	}
	var sizes []float64
	for v := range set {
		sizes = append(sizes, v)
	}
	sort.Float64s(sizes)
	if len(sizes) < 3 {
		fmt.Fprintln(os.Stderr, msg.T("ramroom estimate：最少要 3 個唔同 size，先睇得出係咪直線", "ramroom estimate: needs at least 3 different sizes to tell whether growth is linear"))
		return 2
	}
	lab := *label
	if lab == "" {
		repl := make([]string, len(cmd))
		for i, a := range cmd {
			repl[i] = strings.ReplaceAll(a, "{n}", "N")
		}
		lab = runner.DeriveLabel(repl)
	}
	logx.Event("estimate_start", logx.F{"label": lab, "sizes": sizes, "full": *full, "cmd": cmd})
	s := state.New(c, p)
	var pts [][2]float64
	for _, n := range sizes {
		ns := strconv.FormatFloat(n, 'g', -1, 64)
		probe := lab + "@probe" + ns // one label per size: a small size's peak must not cap a bigger one
		runCmd := make([]string, len(cmd))
		for i, a := range cmd {
			runCmd[i] = strings.ReplaceAll(a, "{n}", ns)
		}
		fmt.Fprintf(os.Stderr, msg.T("ramroom estimate：試跑 n=%s …\n", "ramroom estimate: trial run n=%s …\n"), ns)
		x := exec.Command(self(), append([]string{"run", "--label", probe, "--"}, runCmd...)...)
		x.Stdout, x.Stderr = os.Stderr, os.Stderr
		err := x.Run()
		h := s.LabelStat(probe)
		if err != nil || h == nil {
			logx.Event("estimate_fail", logx.F{"label": lab, "n": n, "error": fmt.Sprint(err)})
			fmt.Fprintf(os.Stderr, msg.T("ramroom estimate：n=%s 試跑失敗（%v），停。\n", "ramroom estimate: trial n=%s failed (%v), stopping.\n"), ns, err)
			return 1
		}
		if h.LastLower {
			fmt.Fprintf(os.Stderr, msg.T("ramroom estimate：n=%s 峰值量唔到（被殺或者開唔到），停。\n", "ramroom estimate: no peak for n=%s (killed or did not start), stopping.\n"), ns)
			return 1
		}
		pts = append(pts, [2]float64{n, h.LastPeak})
		fmt.Fprintf(os.Stderr, msg.T("  n=%8s  峰值 %7.0fMB\n", "  n=%8s  peak %7.0f MB\n"), ns, h.LastPeak)
	}
	f := extrapolate(pts, *full, c.EstimateNonlinear)
	memMB := math.Ceil(f.PredMB)
	logx.Event("estimate_result", logx.F{"label": lab, "points": pts, "full": *full, "pred_mb": f.PredMB,
		"nonlinear": f.Nonlinear, "why": f.Why, "method": f.Method, "suggested_mem_mb": memMB})
	fmt.Printf(msg.T("\n推算 n=%g：大約 %.0fMB（%s；峰值 ≈ %.0f + %.3f × n）\n", "\nestimate for n=%g: about %.0f MB (%s; peak ≈ %.0f + %.3f × n)\n"), *full, f.PredMB, f.Method, f.A, f.B)
	if f.Nonlinear {
		fmt.Printf(msg.T("⚠️ 推唔準：RAM 隨數據量加速上升（%s）。用咗偏保守嘅估計，正式跑最好加 --checkpoint --restart。\n", "⚠️ unreliable: RAM grows faster than the data (%s). This is a high estimate; run the real job with --checkpoint --restart.\n"), f.Why)
	}
	fmt.Printf(msg.T("建議：ramroom run --mem %.0fM --label %s ...（--mem 只用嚟排隊，唔係上限）\n", "suggested: ramroom run --mem %.0fM --label %s ... (--mem is only used for queueing, it is not a limit)\n"), memMB, lab)
	return 0
}
