package daemon

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mcpware/ramroom/internal/events"
	"github.com/mcpware/ramroom/internal/logx"
	"github.com/mcpware/ramroom/internal/msg"
	"github.com/mcpware/ramroom/internal/progress"
	"github.com/mcpware/ramroom/internal/queue"
	"github.com/mcpware/ramroom/internal/runner"
	"github.com/mcpware/ramroom/internal/state"
)

// JobView is one running job as the daemon sees it now (spec-ramd-go §14.1),
// answered live over the socket (`ramroom status`, later the dashboard).
type JobView struct {
	ID           string  `json:"id"`
	Label        string  `json:"label"`
	Owner        string  `json:"owner"`
	OwnerSession string  `json:"owner_session,omitempty"`
	NeedMB       float64 `json:"need_mb"`
	NeedSource   string  `json:"need_source"` // declared (AI's --mem) / variant / label_max / learned / similar / sibling / unknown / oom_regrow / manual
	// NeedRef: for need_source "similar", the similar jobs (spec-ramd-go §16.1)
	NeedRef      string  `json:"need_ref,omitempty"`
	ReservedMB   float64 `json:"reserved_mb"`
	CurMB        float64 `json:"cur_mb"`
	RecentPeakMB float64 `json:"recent_peak_mb"`
	ManualMB     float64 `json:"manual_mb,omitempty"`
	ShrinkInS    float64 `json:"shrink_in_s,omitempty"` // seconds until the reservation starts following use
	ShrinkToMB   float64 `json:"shrink_to_mb,omitempty"`
	RunningS     float64 `json:"running_s"`
	// §16.13 item 3: "flat" or "rising" over the last 3 minutes, and
	// reservation − highest use in the last 10 minutes
	Trend          string  `json:"trend"`
	OverReservedMB float64 `json:"over_reserved_mb"`
	Pooled         bool    `json:"pooled,omitempty"`
	Detached       bool    `json:"detached,omitempty"`
	// §12.5: only what the job printed; absent when it prints no progress
	ProgressPct    float64 `json:"progress_pct,omitempty"`
	RemainingS     float64 `json:"remaining_s,omitempty"`
	ProgressSource string  `json:"progress_source,omitempty"`
}

// manualRes: reservations set by hand (spec-ramd-go §14.2), in memory only:
// gone when the job ends or the daemon restarts.
type manualRes struct {
	mu   sync.Mutex
	mb   map[string]float64
	prog map[string]queue.Progress // §12.5, same lifetime
}

func (m *manualRes) get(id string) (float64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.mb[id]
	return v, ok
}

func (m *manualRes) set(id string, v float64) {
	m.mu.Lock()
	m.mb[id] = v
	m.mu.Unlock()
}

func (m *manualRes) prune(live map[string]bool) {
	m.mu.Lock()
	for id := range m.mb {
		if !live[id] {
			delete(m.mb, id)
		}
	}
	for id := range m.prog {
		if !live[id] {
			delete(m.prog, id)
		}
	}
	m.mu.Unlock()
}

func (m *manualRes) setProgress(id string, p queue.Progress) {
	m.mu.Lock()
	m.prog[id] = p
	m.mu.Unlock()
}

func (m *manualRes) progress(id string) (queue.Progress, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.prog[id]
	return p, ok
}

func (d *Daemon) view(j *state.Job) JobView {
	cur, _ := d.S.Cur(j)
	now := d.nowF()
	v := JobView{ID: j.ID, Label: j.Label, Owner: j.Owner, OwnerSession: j.OwnerSession, NeedMB: j.NeedMB,
		NeedSource: j.NeedSource, NeedRef: j.NeedRef, ReservedMB: math.Round(d.S.ReservedMB(j)), CurMB: math.Round(cur),
		RecentPeakMB: math.Round(d.S.RecentPeakMB(j)), RunningS: math.Round(now - j.AdmittedAt), Detached: j.Detached,
		Trend: d.S.Trend(j), OverReservedMB: math.Round(d.S.OverReservedMB(j)), Pooled: j.Pooled}
	if m, ok := d.manual.get(j.ID); ok {
		v.ManualMB = m
	}
	if p, ok := d.manual.progress(j.ID); ok {
		v.ProgressPct, v.ProgressSource = math.Round(p.Fraction*1000)/10, p.Source
		seen, started, nowT := time.Unix(0, int64(p.SeenAt*1e9)), time.Unix(0, int64(j.AdmittedAt*1e9)), d.Now()
		if left, ok := progress.Remaining(progress.Reading{Fraction: p.Fraction, ETA: p.ETA}, seen, started, nowT); ok {
			v.RemainingS = math.Round(left)
		}
	}
	if left := j.AdmittedAt + d.C.DecayAfter.Seconds() - now; left > 0 {
		v.ShrinkInS = math.Round(left)
		v.ShrinkToMB = math.Round(math.Min(j.NeedMB, d.S.DecayTargetMB(j)))
	}
	return v
}

// tableRows: the running jobs for a waiting job's table, most over-reserved
// first, at most queue.TableRows (spec-ramd-go §16.13 item 3).
func (d *Daemon) tableRows() []queue.TableRow {
	var rows []queue.TableRow
	for _, j := range d.S.RunningJobs() {
		v := d.view(j)
		rows = append(rows, queue.TableRow{ID: v.ID, Owner: v.Owner, Label: v.Label, ReservedMB: v.ReservedMB, CurMB: v.CurMB,
			PeakMB: v.RecentPeakMB, Trend: v.Trend, OverMB: v.OverReservedMB})
	}
	sort.SliceStable(rows, func(a, b int) bool {
		if rows[a].OverMB != rows[b].OverMB {
			return rows[a].OverMB > rows[b].OverMB
		}
		return rows[a].ID < rows[b].ID
	})
	if len(rows) > queue.TableRows {
		rows = rows[:queue.TableRows]
	}
	return rows
}

// control answers the socket ops that are not about waiting in the queue.
func (d *Daemon) control(m queue.Msg) queue.Msg {
	switch m.Op {
	case "working_set_peak":
		d.usage.mu.Lock()
		defer d.usage.mu.Unlock()
		if r := d.usage.jobs[m.ID]; r != nil && r.wsPeak != nil {
			return queue.Msg{Op: "reply", OK: true, Data: *r.wsPeak}
		}
		return queue.Msg{Op: "reply"}
	case "jobs":
		var vs []JobView
		for _, j := range d.S.RunningJobs() {
			vs = append(vs, d.view(j))
		}
		return queue.Msg{Op: "reply", OK: true, Data: vs}
	case "reserve":
		var by ReserveBy
		if m.Data != nil {
			b, _ := json.Marshal(m.Data)
			json.Unmarshal(b, &by)
		}
		return d.reserve(m.ID, m.Arg, by)
	case "note", "say", "inbox", "notes":
		return d.coordOp(m)
	case "progress":
		b, _ := json.Marshal(m.Data)
		var p queue.Progress
		if json.Unmarshal(b, &p) != nil || p.Fraction < 0 || p.Fraction > 1 {
			return queue.Msg{Op: "reply", Text: "bad progress"}
		}
		d.manual.setProgress(m.ID, p)
		return queue.Msg{Op: "reply", OK: true}
	}
	return queue.Msg{Op: "reply", Text: "unknown op " + m.Op}
}

// ReserveBy is who asks `ramroom reserve` and why (spec-ramd-go §16.13 item 3).
// Empty Owner = not known (an older client): treated as a person, as before.
type ReserveBy struct {
	Owner   string `json:"owner,omitempty"`
	Session string `json:"session,omitempty"`
	Why     string `json:"why,omitempty"`
}

// isAI: owners other than a person or a service are AI sessions (Claude, Codex),
// the same split IsDaily uses.
func (b ReserveBy) isAI() bool { return b.Owner != "" && b.Owner != "human" && b.Owner != "service" }

// owns: the job was started by this same session.
func (b ReserveBy) owns(j *state.Job) bool {
	if b.Session != "" && j.OwnerSession != "" {
		return b.Session == j.OwnerSession
	}
	return b.Owner == j.Owner
}

// reserve: spec-ramd-go §14.2. Never below what the job uses now. An AI may
// lower another session's job only with a reason, and never raise it (§16.13).
func (d *Daemon) reserve(id, size string, by ReserveBy) queue.Msg {
	mb, ok, err := runner.ParseSizeMB(size)
	if err != nil || !ok || mb <= 0 {
		return queue.Msg{Op: "reply", Text: fmt.Sprintf(msg.T("大細唔啱：%q（例如 3G、800M）", "bad size %q (e.g. 3G, 800M)"), size)}
	}
	var j *state.Job
	for _, r := range d.S.RunningJobs() {
		if r.ID == id || len(id) >= 4 && strings.HasPrefix(r.ID, id) {
			if j != nil {
				return queue.Msg{Op: "reply", Text: msg.T("唔止一個 job 對得上，用完整 id", "more than one job matches; use the full id")}
			}
			j = r
		}
	}
	if j == nil {
		return queue.Msg{Op: "reply", Text: fmt.Sprintf(msg.T("冇行緊嘅 job %s", "no running job %s"), id)}
	}
	cur, _ := d.S.Cur(j)
	before := d.S.ReservedMB(j)
	why := strings.TrimSpace(by.Why)
	byAI := by.isAI() && !by.owns(j)
	if byAI && mb > before {
		logx.Event("reserve_refused", logx.F{"job": j.ID, "by": by.Owner, "why": "ai_raise", "before_mb": math.Round(before), "set_mb": mb})
		return queue.Msg{Op: "reply", Text: fmt.Sprintf(msg.T("AI 唔可以調高人哋嘅預留（%s 而家預留 %.1fG）", "an AI may not raise another session's reservation (%s reserves %.1f G now)"), j.Label, before/1024)}
	}
	if byAI && why == "" {
		logx.Event("reserve_refused", logx.F{"job": j.ID, "by": by.Owner, "why": "no_reason", "before_mb": math.Round(before), "set_mb": mb})
		return queue.Msg{Op: "reply", Text: fmt.Sprintf(msg.T("調低人哋（%s）嘅 job 要寫原因：ramroom reserve %s %s --why \"<原因>\"", "lowering another session's job (%s) needs a reason: ramroom reserve %s %s --why \"<reason>\""), j.Owner, j.ID, size)}
	}
	if mb < cur {
		logx.Event("reserve_refused", logx.F{"job": j.ID, "by": by.Owner, "why": "below_use", "cur_mb": math.Round(cur), "set_mb": mb})
		return queue.Msg{Op: "reply", Text: fmt.Sprintf(msg.T("唔可以調到低過佢而家用緊嘅 %.0fMB", "cannot set it below the %.0f MB it uses now"), cur)}
	}
	d.manual.set(j.ID, mb)
	after := d.S.ReservedMB(j)
	f := logx.F{"job": j.ID, "label": j.Label, "before_mb": math.Round(before), "set_mb": mb, "after_mb": math.Round(after),
		"by": by.Owner, "by_session": by.Session, "reason": why}
	if byAI {
		f["owner"] = j.Owner
		logx.Event("reserve_by_ai", f)
	} else {
		logx.Event("reserve_manual", f)
	}
	text := fmt.Sprintf(msg.T("預留由 %.1fG 調到 %.1fG（人手）", "reservation changed from %.1f G to %.1f G (by hand)"), before/1024, after/1024)
	if byAI {
		text = fmt.Sprintf(msg.T("預留由 %.1fG 調到 %.1fG（%s 調，原因：%s）", "reservation changed from %.1f G to %.1f G (by %s, reason: %s)"), before/1024, after/1024, by.Owner, why)
	} else if why != "" {
		text += fmt.Sprintf(msg.T("，原因：%s", ", reason: %s"), why)
	}
	if after < mb {
		text += fmt.Sprintf(msg.T("；自動放位已經縮到 %.1fG，用細嗰個", "; it had already shrunk to %.1f G on its own, the smaller one counts"), after/1024)
	}
	if j.OwnerSession != "" {
		events.Append(d.C.EventsFile(), events.Event{Session: j.OwnerSession, Job: j.ID, Label: j.Label, Kind: "reserve", Text: text})
	}
	if after < before {
		text += msg.T("。提醒：調低咗會放其他工作入嚟；之後如果唔夠位，ramroom 會先停用多過預留最多嘅工作，即係呢個。", ". Note: lowering it lets other jobs in; if memory then runs short, ramroom first stops the job furthest over its reservation, which may be this one.")
	}
	d.Q.Kick()
	return queue.Msg{Op: "reply", OK: true, Text: j.Label + ": " + text}
}
