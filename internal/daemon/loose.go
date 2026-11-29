package daemon

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/mcpware/ramroom/internal/events"
	"github.com/mcpware/ramroom/internal/logx"
	"github.com/mcpware/ramroom/internal/msg"
	"github.com/mcpware/ramroom/internal/plat"
	"github.com/mcpware/ramroom/internal/runner"
	"github.com/mcpware/ramroom/internal/sessions"
	"github.com/mcpware/ramroom/internal/state"
)

// spec-ramd-go §7.1: processes an AI session started without `ramroom run`
// ("loose jobs") are watched for runaways too, and anything flagged runaway
// gets oom_score_adj 1000 so the kernel kills it before an idle session.

const looseSampleS = 5.0

type looseJob struct {
	key   string
	root  plat.Proc
	big   plat.Proc // the process in the tree using the most memory (named in notices)
	tree  []plat.Proc
	owner string // Claude session id, "" if none (e.g. Codex)
	label string
	mb    float64
}

func isAI(p plat.Proc) bool {
	n := sessions.ProgramNames(p.Args, p.Name)
	return n["claude"] || n["codex"]
}

// isRamroom: a process of ramroom's own job machinery (the supervisor, the
// scope wrapper, the daemon, the monitor). Other ramroom subcommands, such as
// the _hog test helper, are ordinary processes.
func isRamroom(p plat.Proc) bool {
	if !sessions.ProgramNames(p.Args, p.Name)["ramroom"] {
		return false
	}
	for _, a := range p.Args[min(1, len(p.Args)):] {
		switch a {
		case "run", "_exec", "daemon", "watch", "estimate":
			return true
		}
		if !strings.HasPrefix(a, "-") {
			return false
		}
	}
	return len(p.Args) == 0
}

// looseJobs: every child of an AI process that is not an AI process itself,
// with its whole subtree, leaving out ramroom subtrees (already §7 jobs).
func looseJobs(procs []plat.Proc) []*looseJob {
	by := map[int]plat.Proc{}
	kids := map[int][]plat.Proc{}
	for _, p := range procs {
		by[p.PID] = p
		kids[p.PPID] = append(kids[p.PPID], p)
	}
	var collect func(p plat.Proc, depth int, out *[]plat.Proc)
	collect = func(p plat.Proc, depth int, out *[]plat.Proc) {
		if depth > 64 || isRamroom(p) {
			return
		}
		*out = append(*out, p)
		for _, k := range kids[p.PID] {
			collect(k, depth+1, out)
		}
	}
	var out []*looseJob
	for _, p := range procs {
		parent, ok := by[p.PPID]
		if !ok || !isAI(parent) || isAI(p) || isRamroom(p) {
			continue
		}
		lj := &looseJob{key: fmt.Sprintf("loose-%d-%d", p.PID, p.Start), root: p, label: runner.DeriveLabel(p.Args)}
		collect(p, 0, &lj.tree)
		for _, q := range lj.tree {
			lj.mb += q.RSSMB
			if q.RSSMB >= lj.big.RSSMB {
				lj.big = q
			}
		}
		// the root is often the Bash tool's shell wrapper; name the real hog
		lj.label = runner.DeriveLabel(lj.big.Args)
		out = append(out, lj)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].key < out[j].key })
	return out
}

// raiseOOM sets oom_score_adj 1000 on procs (Linux; a no-op elsewhere).
func (d *Daemon) raiseOOM(what string, procs []plat.Proc) {
	if len(procs) == 0 {
		return
	}
	n := 0
	if d.acting() {
		for _, p := range procs {
			if d.P.SetOOMAdj(p.PID, 1000) {
				n++
			}
		}
	}
	logx.Event("oom_adj_runaway", logx.F{"target": what, "processes": len(procs), "set": n, "dry_run": !d.acting()})
}

// jobProcs: the processes of a ramroom job, from the process table.
func (d *Daemon) jobProcs(j *state.Job, procs []plat.Proc) []plat.Proc {
	var out []plat.Proc
	for _, p := range procs {
		switch j.Handle.Mode {
		case "systemd":
			if j.Handle.Unit != "" && d.P.UnitOfPID(p.PID) == j.Handle.Unit {
				out = append(out, p)
			}
		case "pgroup":
			if j.Handle.PGID > 0 && p.PGID == j.Handle.PGID {
				out = append(out, p)
			}
		}
	}
	return out
}

func (d *Daemon) checkLoose(mi plat.MemInfo, now float64) {
	if now-d.lastLoose < looseSampleS {
		return
	}
	d.lastLoose = now
	procs, err := d.P.Procs()
	if err != nil {
		logx.Event("error", logx.F{"where": "loose_procs", "error": err.Error()})
		return
	}
	seen := map[string]bool{}
	cur := map[string]*looseJob{}
	for _, lj := range looseJobs(procs) {
		seen[lj.key] = true
		cur[lj.key] = lj
		d.runaway.add(lj.key, now, lj.mb)
		hit, why := d.runaway.judge(lj.key, now, mi.AvailMB, d.C)
		was := d.runaway.flagged[lj.key]
		if !hit {
			if was {
				delete(d.runaway.flagged, lj.key)
				logx.Event("runaway_cleared", logx.F{"job": lj.key, "label": lj.label, "loose": true})
			}
			continue
		}
		if was {
			continue
		}
		d.runaway.flagged[lj.key] = true
		d.runaway.why[lj.key] = why
		lj.owner = d.T.SessionOfAncestor(procs, lj.root.PID)
		cmd := trunc(strings.Join(lj.big.Args, " "), 120)
		d.raiseOOM(lj.key, lj.tree)
		ev := "runaway_observed"
		if d.C.RunawayAction == "act" {
			ev = "runaway"
		}
		logx.Event(ev, logx.F{"job": lj.key, "label": lj.label, "loose": true, "pid": lj.root.PID, "cmd": cmd,
			"big_pid": lj.big.PID, "owner_session": lj.owner, "why": why, "cur_mb": math.Round(lj.mb), "shadow": d.Shadow})
		if d.C.RunawayAction == "act" && d.acting() && lj.owner != "" {
			events.Append(d.C.EventsFile(), events.Event{Session: lj.owner, Job: lj.key, Label: lj.label, Kind: "runaway",
				Text: fmt.Sprintf(msg.T("你開嘅程序 pid %d（%s，冇經 ramroom）好似失控：%s。就爆嗰陣 ramroom 會第一個停佢（連子程序）；要即刻停就終止 pid %d。",
					"a process you started without ramroom, pid %d (%s), looks like a runaway: %s. If memory runs out, ramroom stops it (and its children) first; to stop it now, end pid %d."),
					lj.big.PID, cmd, why, lj.big.PID)})
		}
	}
	for key := range d.loose {
		if !seen[key] { // gone: forget its samples
			delete(d.runaway.samples, key)
			delete(d.runaway.flagged, key)
			delete(d.runaway.why, key)
		}
	}
	for key, lj := range cur {
		if old := d.loose[key]; old != nil && lj.owner == "" {
			lj.owner = old.owner
		}
	}
	d.loose = cur
}

// looseStep: tier 0 for flagged loose jobs (act only): stop the whole tree.
func (d *Daemon) looseStep() *Action {
	keys := make([]string, 0, len(d.loose))
	for k := range d.loose {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		lj := d.loose[k]
		if !d.runaway.flagged[k] || d.done(k) || !d.P.ProcAlive(lj.root.PID, lj.root.Start) {
			continue
		}
		tree := lj.tree
		return d.act("0-runaway", k, fmt.Sprintf(msg.T("失控（%s），冇經 ramroom，pid %d %s", "runaway (%s), not started through ramroom, pid %d %s"),
			d.runaway.why[k], lj.big.PID, trunc(strings.Join(lj.big.Args, " "), 60)),
			func() error {
				var first error
				for _, q := range tree {
					key := fmt.Sprintf("proc-%d", q.PID)
					d.stopping[key] = d.Now()
					d.procStop[key] = q
					if err := d.P.StopProc(q.PID, q.Start, false); err != nil && first == nil {
						first = err
					}
				}
				return first
			})
	}
	return nil
}
