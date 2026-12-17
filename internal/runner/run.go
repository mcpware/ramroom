package runner

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"github.com/mcpware/ramroom/internal/msg"
	"io"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/mcpware/ramroom/internal/config"
	"github.com/mcpware/ramroom/internal/events"
	"github.com/mcpware/ramroom/internal/logx"
	"github.com/mcpware/ramroom/internal/plat"
	"github.com/mcpware/ramroom/internal/queue"
	"github.com/mcpware/ramroom/internal/sessions"
	"github.com/mcpware/ramroom/internal/state"
)

// Options are the `ramroom run` flags.
type Options struct {
	Mem        string
	Label      string
	Checkpoint bool
	Restart    bool
	MaxWait    float64 // seconds; <0 = forever
	Detach     bool
	Urgent     string // spec-ramd-go §12.4: why this job is urgent ("" = not)
	Cmd        []string
	// set on the detached child
	DetachedChild bool
	ID            string // detached child: the id the parent already printed
	Owner         string
	LogPath       string
}

// Runner holds everything `ramroom run` needs.
type Runner struct {
	C      *config.Config
	P      plat.Platform
	S      *state.Store
	T      *sessions.Tracker
	A      *Admitter
	Self   string // path of this executable
	Stderr io.Writer
	Env    func(string) string
	// note: the --checkpoint reminder waiting to be printed after the
	// queue or start line (front-end QA N1); handoff: the detached child's
	// file telling the parent it queued or started (QA B2, N3), "" = told.
	note    bool
	handoff string
}

// New builds a Runner.
func New(c *config.Config, p plat.Platform, self string) *Runner {
	s := state.New(c, p)
	return &Runner{C: c, P: p, S: s, T: sessions.NewTracker(c, p), A: &Admitter{C: c, P: p, S: s}, Self: self,
		Stderr: os.Stderr, Env: os.Getenv}
}

func (r *Runner) say(format string, a ...any) { fmt.Fprintf(r.Stderr, "ramroom: "+format+"\n", a...) }

// Checkpoint-note thresholds (spec-ramd-go §3 item 6; judgment, not measured).
const (
	noteBigMB    = 1024
	noteLongSecs = 600
)

// CheckpointNote: remind about --checkpoint only for big or long jobs
// (spec-ramd-go §3 item 6). A label never seen and with no --mem is not known
// to be either, so it gets no note.
func CheckpointNote(checkpoint, needKnown bool, needMB, longestSecs float64) bool {
	if checkpoint {
		return false
	}
	return (needKnown && needMB >= noteBigMB) || longestSecs >= noteLongSecs
}

// NewID is a 10-hex-char job id.
func NewID() string {
	b := make([]byte, 5)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func nowF() float64 { return float64(time.Now().UnixNano()) / 1e9 }

func (r *Runner) notify(j *state.Job, kind, text string) {
	if !j.Detached { // a foreground job's session sees stderr already (spec-ramd §3b.5)
		return
	}
	if err := events.Append(r.C.EventsFile(), events.Event{Session: j.OwnerSession, Job: j.ID, Label: j.Label,
		Kind: kind, Text: text}); err != nil {
		logx.Event("error", logx.F{"where": "event_append", "job": j.ID, "error": err.Error()})
	}
	logx.Event("notice", logx.F{"job": j.ID, "kind": kind, "session": j.OwnerSession})
}

// EnsureDaemon starts a daemon if none is running (spec-ramd-go §4.5). A
// daemon holds daemon.lock for its whole life; if we can take the lock,
// nobody holds it. Whether one is running is decided by the lock alone: the
// queue lives in the Go daemon (§13.2), so a Python ramd writing daemon.json
// in the same state dir does not count.
func EnsureDaemon(c *config.Config, p plat.Platform, s *state.Store, self string) {
	if c.NoAutostart {
		return
	}
	rel, ok, _ := s.TryLock(c.DaemonLock())
	if !ok {
		return
	}
	rel()
	pid, err := p.StartDetached([]string{self, "daemon"}, c.StateDir, os.Environ(), filepath.Join(c.StateDir, "daemon.out"))
	logx.Event("daemon_autostart", logx.F{"pid": pid, "error": errString(err)})
}

// daemonWait is how long `ramroom run` keeps trying to reach a daemon before
// giving up (spec-ramd-go §13.2; judgment: a daemon starts in well under a
// second, a restart by systemd takes a few).
const daemonWait = 30 * time.Second

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

const (
	overrideMinRecords = 3 // spec §18.2 判斷值
	overrideFactor     = 2 // spec §18.2 判斷值
)

func (r *Runner) overrideHint(label, variant string, declared float64) {
	peaks := r.S.VariantPeaks(label, variant)
	if len(peaks) < overrideMinRecords {
		return
	}
	used := state.Percentile(peaks, r.C.PeakPctl)
	if declared == used || (declared < overrideFactor*used && used < overrideFactor*declared) {
		return
	}
	peak := slices.Max(peaks)
	r.say(msg.T("你報 %.1f GB，呢條指令最近 %d 次最高 %.1f GB，用 %.1f GB 排隊", "You declared %.1f GB. Across its last %d runs, this command peaked at %.1f GB. Queuing with %.1f GB."), declared/1024, len(peaks), peak/1024, used/1024)
	logx.Event("mem_overridden", logx.F{"variant": variant, "declared_mb": declared, "record_count": len(peaks), "max_peak_mb": peak, "need_mb": used})
}

// Run is `ramroom run`. Returns the exit code to use.
func (r *Runner) Run(o Options) (code int) {
	cmd := o.Cmd
	if len(cmd) > 0 && cmd[0] == "--" {
		cmd = cmd[1:]
	}
	if len(cmd) == 0 {
		r.say(msg.T("冇指令。用法：ramroom run [--mem 3G] -- <cmd...>", "no command. Usage: ramroom run [--mem 3G] -- <cmd...>"))
		return 2
	}
	if !r.C.Configured {
		r.say(msg.T("ramroom 未設定。叫你個 AI 跟 ramroom skill 問你幾條問題，或者自己行 `ramroom setup`（spec：未設定唔開 job）。", "not set up yet. Ask your AI to go through the ramroom skill's setup questions with you, or run `ramroom setup`. No job starts until then."))
		return ExitNotConfigured
	}
	if err := r.C.EnsureDirs(); err != nil {
		r.say("%v", err)
		return 1
	}
	declared, hasDeclared, err := ParseSizeMB(o.Mem)
	if err != nil {
		r.say("%v", err)
		return 2
	}
	if o.Urgent != "" && strings.TrimSpace(o.Urgent) == "" {
		r.say(msg.T("--urgent 要寫原因，例如 --urgent \"用家等緊睇結果\"", "--urgent needs a reason, e.g. --urgent \"the user is waiting for the result\""))
		return 2
	}
	label := o.Label
	if label == "" {
		label = DeriveLabel(cmd)
	}
	variant := DeriveVariant(cmd)
	if hasDeclared && !o.DetachedChild {
		r.overrideHint(label, variant, declared)
	}
	if o.Detach && !o.DetachedChild {
		return r.detach(o, cmd)
	}
	if o.DetachedChild && o.ID != "" {
		r.handoff = HandoffPath(r.C, o.ID)
		defer func() { r.handOff(Handoff{State: "ended", Code: code}) }() // only if neither queued nor started was said
	}
	EnsureDaemon(r.C, r.P, r.S, r.Self)

	owner := o.Owner
	if owner == "" {
		procs, _ := r.P.Procs()
		owner = r.T.Owner(procs, os.Getpid(), r.Env)
	}
	est := r.A.Estimate(label, variant, declared, hasDeclared) // spec-ramd §3.4, spec-ramd-go §16.1, §16.12
	learned, _ := r.S.LearnedNeedMB(label)
	cwd, _ := os.Getwd()
	id := o.ID
	if id == "" {
		id = NewID()
	}
	j := &state.Job{ID: id, Label: label, Owner: owner, OwnerSession: r.Env("CLAUDE_CODE_SESSION_ID"),
		NeedMB: math.Round(est.MB), NeedKnown: est.Known, NeedSource: est.Source, NeedRef: est.Ref, Variant: variant, Checkpoint: o.Checkpoint,
		Restart: o.Restart, Cmd: cmd, Cwd: cwd, ClientPID: os.Getpid(), Created: nowF(),
		Detached: o.DetachedChild, LogPath: o.LogPath}
	j.ClientStart = startOfSelf(r.P)
	logx.Event("run_request", logx.F{"job": j.ID, "label": label, "owner": owner, "owner_session": j.OwnerSession,
		"declared_mb": declared, "learned_mb": learned, "need_mb": j.NeedMB, "need_source": j.NeedSource,
		"need_ref": j.NeedRef, "variant": variant, "checkpoint": o.Checkpoint,
		"restart": o.Restart, "detached": j.Detached, "cmd": cmd, "platform": r.P.Name()})
	if longest := r.S.LabelLongestSecs(label); CheckpointNote(o.Checkpoint, j.NeedKnown, j.NeedMB, longest) {
		// printed after the queue or start line, once per label a day (front-end QA N1)
		logx.Event("checkpoint_note_due", logx.F{"job": j.ID, "label": label, "need_mb": j.NeedMB, "need_known": j.NeedKnown, "longest_secs": longest})
		r.note = true
	}
	if j.NeedSource == "similar" || j.NeedSource == "label_max" { // spec-ramd-go §16.1, §16.12: say where a guess came from
		r.say("%s: %s", label, NeedSourceText(j.NeedSource, j.NeedRef, j.NeedMB))
	}
	j.Daily = IsDaily(r.C, cwd, owner)
	prio := 3 // spec-ramd §3 4: restart 0, human 1, daily 2, other 3
	if owner == "human" {
		prio = 1
	} else if j.Daily {
		prio = 2
	}
	attempt, ooms := 0, 0
	for {
		attempt++
		if code := r.waitAdmission(j, prio, o.MaxWait, o.Urgent); code != 0 {
			return code
		}
		t0 := time.Now()
		rc, peak, oomKills, lowerBound := r.launch(j)
		r.S.UnregisterRunning(j.ID)
		stopped, wasStopped := r.S.PopStopped(j.ID)
		oom := oomKills > 0 && rc != 0
		if oomKills > 0 && rc == 0 {
			logx.Event("oom_child", logx.F{"job": j.ID, "rc": rc, "oom_kills": oomKills})
		}
		secs := math.Round(time.Since(t0).Seconds()*10) / 10
		r.S.RecordRun(state.HistoryRec{T: nowF(), Label: label, Owner: owner, NeedMB: j.NeedMB, PeakMB: math.Round(peak),
			PeakMeasured: !lowerBound, PeakLowerBound: lowerBound || oom, Secs: secs, RC: rc, OOMKill: oom, StoppedByRamd: wasStopped,
			Attempt: attempt, Platform: r.P.Name(), Variant: variant})
		logx.Event("job_end", logx.F{"job": j.ID, "label": label, "rc": rc, "peak_mb": math.Round(peak), "oom_kill": oom,
			"stopped_by_ramd": wasStopped, "secs": secs})
		if oom {
			ooms++
			if r.afterOOM(j, ooms, rc, peak) {
				j.ID, prio = NewID(), 0
				continue
			}
			return rc
		}
		if wasStopped && o.Restart {
			r.say(msg.T("%s 因為 RAM 唔夠被 ramroom 停咗（%s），排返隊頭，有位自動重開。", "%s was stopped by ramroom for lack of RAM (%s); queued again at the front, it restarts when there is room."), label, stopped.Reason)
			r.notify(j, "stopped", fmt.Sprintf(msg.T("RAM 唔夠，ramroom 停咗呢個 job（%s）；有 --restart，已經排返隊頭，有位自動重開。", "ramroom stopped this job for lack of RAM (%s). It has --restart, so it is queued again at the front and restarts when there is room."), stopped.Reason))
			j.ID, prio = NewID(), 0
			continue
		}
		if wasStopped {
			r.say(msg.T("%s 因為 RAM 唔夠被 ramroom 停咗（%s）。", "%s was stopped by ramroom for lack of RAM (%s)."), label, stopped.Reason)
			r.notify(j, "stopped", fmt.Sprintf(msg.T("RAM 唔夠，ramroom 停咗呢個 job（%s）；冇 --restart，唔會自動重開。", "ramroom stopped this job for lack of RAM (%s). It has no --restart, so it will not restart by itself."), stopped.Reason))
			return rc
		}
		r.notify(j, "finished", fmt.Sprintf(msg.T("完咗，exit %d，用咗 %.1f 分鐘，最高 %.0fMB。log：%s", "finished: exit %d after %.1f min, peak %.0f MB. Log: %s"), rc, secs/60, peak, j.LogPath))
		return rc
	}
}

func startOfSelf(p plat.Platform) uint64 {
	procs, err := p.Procs()
	if err != nil {
		return 0
	}
	for _, pr := range procs {
		if pr.PID == os.Getpid() {
			return pr.Start
		}
	}
	return 0
}

// detach starts this same `ramroom run` as a background supervisor and returns
// at once (spec-ramd-go §1). The child inherits the env, so it still knows
// CLAUDE_CODE_SESSION_ID; the owner is resolved here, where the parent chain
// still leads to the session.
func (r *Runner) detach(o Options, cmd []string) int {
	procs, _ := r.P.Procs()
	owner := r.T.Owner(procs, os.Getpid(), r.Env)
	id := NewID()
	logPath := filepath.Join(r.C.JobLogDir(), id+".log")
	argv := []string{r.Self, "run", "--_detached-child", "--_id", id, "--_owner", owner, "--_log", logPath}
	if o.Mem != "" {
		argv = append(argv, "--mem", o.Mem)
	}
	if o.Label != "" {
		argv = append(argv, "--label", o.Label)
	}
	if o.Checkpoint {
		argv = append(argv, "--checkpoint")
	}
	if o.Restart {
		argv = append(argv, "--restart")
	}
	if o.MaxWait >= 0 {
		argv = append(argv, "--max-wait", fmt.Sprint(o.MaxWait))
	}
	if o.Urgent != "" {
		argv = append(argv, "--urgent", o.Urgent)
	}
	argv = append(argv, "--")
	argv = append(argv, cmd...)
	cwd, _ := os.Getwd()
	pid, err := r.P.StartDetached(argv, cwd, os.Environ(), logPath)
	if err != nil {
		r.say(msg.T("開唔到背景 job：%v", "could not start the background job: %v"), err)
		return 1
	}
	logx.Event("detach", logx.F{"supervisor_pid": pid, "log": logPath, "owner": owner, "cmd": cmd})
	// front-end QA B2, N3: say "started" only once admitted; when queued, wait
	// until `ramroom status` shows it before answering
	h, ok := AwaitHandoff(HandoffPath(r.C, id), detachWait)
	if ok && h.State == "queued" {
		AwaitStatus(r.C, id, statusWait(r.C))
	}
	line, code := DetachLine(id, pid, logPath, h, ok, r.Env("CLAUDE_CODE_SESSION_ID") != "")
	fmt.Fprintln(os.Stdout, line)
	if r.Env("CLAUDE_CODE_SESSION_ID") == "" {
		r.say(msg.T("注意：冇 CLAUDE_CODE_SESSION_ID，job 完咗冇 session 收通知；用 `ramroom status` 睇。", "note: no CLAUDE_CODE_SESSION_ID, so no session will be told when the job ends; see `ramroom status`."))
	}
	return code
}

// detachWait: how long `--detach` waits for its supervisor to join the queue
// or start (judgment: the supervisor itself waits up to daemonWait for a
// daemon, plus a little).
const detachWait = daemonWait + 5*time.Second

// statusWait: how long a queued `--detach` waits for status.json to list the
// job (written every CheckInterval by the daemon; judgment: three rounds).
func statusWait(c *config.Config) time.Duration {
	if w := 3 * c.CheckInterval; w > time.Second {
		return w
	}
	return time.Second
}

// Handoff is what a detached supervisor tells the `--detach` that started it:
// queued (with position and reason), started, or ended before it started.
type Handoff struct {
	State  string  `json:"state"` // queued / started / ended
	Pos    int     `json:"pos,omitempty"`
	Reason string  `json:"reason,omitempty"`
	Code   int     `json:"code,omitempty"`
	T      float64 `json:"t"`
}

// HandoffPath is the handoff file of job id, next to its log.
func HandoffPath(c *config.Config, id string) string {
	return filepath.Join(c.JobLogDir(), id+".handoff.json")
}

// handOff writes the handoff once (detached supervisor only).
func (r *Runner) handOff(h Handoff) {
	if r.handoff == "" {
		return
	}
	path := r.handoff
	r.handoff = ""
	h.T = nowF()
	err := state.WriteJSON(path, h)
	logx.Event("handoff", logx.F{"state": h.State, "pos": h.Pos, "code": h.Code, "error": errString(err)})
}

// AwaitHandoff waits up to timeout for the supervisor's handoff file, reads
// and removes it.
func AwaitHandoff(path string, timeout time.Duration) (Handoff, bool) {
	t0 := time.Now()
	for {
		var h Handoff
		if state.ReadJSON(path, &h) && h.State != "" {
			os.Remove(path)
			logx.Event("handoff_seen", logx.F{"state": h.State, "pos": h.Pos, "waited_ms": time.Since(t0).Milliseconds()})
			return h, true
		}
		if time.Since(t0) >= timeout {
			logx.Event("handoff_timeout", logx.F{"path": path, "waited_ms": time.Since(t0).Milliseconds()})
			return Handoff{}, false
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// AwaitStatus waits up to timeout until status.json lists job id in the queue
// or among the running jobs, so `ramroom status` right after shows it (QA N3).
func AwaitStatus(c *config.Config, id string, timeout time.Duration) bool {
	t0 := time.Now()
	for {
		var st struct {
			Jobs  []struct{ ID string } `json:"jobs"`
			Queue []struct{ ID string } `json:"queue"`
		}
		if state.ReadJSON(c.StatusFile(), &st) {
			for _, l := range [][]struct{ ID string }{st.Queue, st.Jobs} {
				for _, x := range l {
					if x.ID == id {
						logx.Event("detach_status", logx.F{"job": id, "seen": true, "waited_ms": time.Since(t0).Milliseconds()})
						return true
					}
				}
			}
		}
		if time.Since(t0) >= timeout {
			logx.Event("detach_status", logx.F{"job": id, "seen": false, "waited_ms": time.Since(t0).Milliseconds()})
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// DetachLine is what `--detach` prints, and its exit code.
func DetachLine(id string, pid int, logPath string, h Handoff, ok, session bool) (string, int) {
	if !ok {
		return fmt.Sprintf(msg.T("ramroom：job %s 交咗畀背景 supervisor（pid %d），佢未入到隊；用 `ramroom status` 睇；log %s",
			"ramroom: job %s was handed to a background supervisor (pid %d), which has not joined the queue yet; see `ramroom status`; log %s"), id, pid, logPath), 0
	}
	switch h.State {
	case "queued":
		when := msg.T("開始嗰陣會通知你", "you will get a notice when it starts")
		if !session {
			when = msg.T("幾時開始睇 `ramroom status`", "see `ramroom status` for when it starts")
		}
		return fmt.Sprintf(msg.T("ramroom：job %s 喺背景排緊隊（第 %d 位）：%s；%s。supervisor pid %d；log %s",
			"ramroom: job %s queued in background (#%d): %s; %s. Supervisor pid %d; log %s"), id, h.Pos, h.Reason, when, pid, logPath), 0
	case "started":
		return fmt.Sprintf(msg.T("ramroom：job %s 已經喺背景開始（supervisor pid %d）；log %s",
			"ramroom: job %s started in background (supervisor pid %d); log %s"), id, pid, logPath), 0
	}
	code := h.Code
	if code == 0 {
		code = 1
	}
	return fmt.Sprintf(msg.T("ramroom：背景 job %s 未開始就完咗（exit %d）；log %s",
		"ramroom: background job %s ended before it started (exit %d); log %s"), id, h.Code, logPath), code
}

// checkpointNote prints the --checkpoint reminder once, after the queue or
// start line, and at most once per label a day (front-end QA N1; the day is
// kept in learned.json).
func (r *Runner) checkpointNote(j *state.Job) {
	if !r.note {
		return
	}
	r.note = false
	day := r.S.Now().Format("2006-01-02")
	if !r.S.TakeNoteDay(j.Label, day) {
		logx.Event("checkpoint_note_skipped", logx.F{"job": j.ID, "label": j.Label, "day": day, "why": "shown today"})
		return
	}
	logx.Event("checkpoint_note", logx.F{"job": j.ID, "label": j.Label, "need_mb": j.NeedMB, "day": day})
	r.say(msg.T("提醒：呢個 job 冇 --checkpoint。RAM 唔夠要停佢嗰陣，佢會由頭再嚟；長 job 請寫 checkpoint，再加 --checkpoint --restart。", "note: this job has no --checkpoint. If ramroom has to stop it for lack of RAM, it starts over. For long jobs, save progress on SIGTERM and add --checkpoint --restart."))
}

// waitAdmission queues j in the daemon and blocks until it may start
// (spec-ramd §3.4-6, spec-ramd-go §13.2). If the daemon goes away, j joins the
// next one with its original place.
func (r *Runner) waitAdmission(j *state.Job, prio int, maxWait float64, urgent string) int {
	t0 := time.Now()
	queuedAt := nowF()
	j.Prio, j.QueuedAt = prio, queuedAt
	var deadline time.Time
	if maxWait >= 0 {
		deadline = t0.Add(time.Duration(maxWait * float64(time.Second)))
	}
	var lastReport time.Time
	notified := false
	lastReason := ""
	logx.Event("queue_enter", logx.F{"job": j.ID, "label": j.Label, "owner": j.Owner, "need_mb": j.NeedMB,
		"need_source": j.NeedSource, "prio": prio})
	onWait := func(pos int, reason string, tbl *queue.Table) {
		if pos == 0 { // a note from the daemon (an urgent mark refused)
			r.say("%s", reason)
			return
		}
		lastReason = reason
		now := time.Now()
		table := WaitTable(tbl) // spec-ramd-go §16.13 item 3: the daemon decides when one is due
		if table != "" || lastReport.IsZero() || now.Sub(lastReport) >= r.C.WaitReport {
			r.say(msg.T("排緊隊（第 %d 位）%s：%s", "queued (#%d) %s: %s"), pos, j.Label, reason)
			if table != "" {
				fmt.Fprintln(r.Stderr, table)
			}
			r.handOff(Handoff{State: "queued", Pos: pos, Reason: reason})
			r.checkpointNote(j)
			logx.Event("queue_wait", logx.F{"job": j.ID, "pos": pos, "reason": reason, "table": table != ""})
			if !notified {
				text := fmt.Sprintf(msg.T("排緊隊（第 %d 位）：%s", "queued (#%d): %s"), pos, reason)
				if t := NeedSourceText(j.NeedSource, j.NeedRef, j.NeedMB); t != "" && j.NeedSource != "learned" && j.NeedSource != "sibling" { // spec-ramd-go §16.1, §16.12
					text += msg.T("。", ". ") + t
				}
				if table != "" {
					text += "\n" + table
				}
				r.notify(j, "queued", text)
				notified = true
			} else if table != "" {
				r.notify(j, "queued", fmt.Sprintf(msg.T("仲排緊隊（第 %d 位）：%s", "still queued (#%d): %s"), pos, reason)+"\n"+table)
			}
			lastReport = now
		}
	}
	lostSince := time.Time{}
	for {
		conn, err := queue.Dial(r.C.SocketFile(), time.Second)
		if err != nil {
			if lostSince.IsZero() {
				lostSince = time.Now()
			}
			EnsureDaemon(r.C, r.P, r.S, r.Self)
			if !deadline.IsZero() && time.Now().After(deadline) {
				logx.Event("queue_timeout", logx.F{"job": j.ID, "waited_s": math.Round(time.Since(t0).Seconds()), "reason": "no daemon"})
				r.say(msg.T("等咗 %.0f 秒都未有位，放棄（exit %d）：%s", "no room after %.0f s, giving up (exit %d): %s"), maxWait, ExitTimeout, lastReason)
				return ExitTimeout
			}
			if time.Since(lostSince) > daemonWait {
				logx.Event("error", logx.F{"where": "queue_dial", "job": j.ID, "error": err.Error()})
				r.say(msg.T("搵唔到 ramroom daemon（%v）。`ramroom daemon` 有冇開到？呢個 job 冇開。", "cannot reach the ramroom daemon (%v). Is `ramroom daemon` able to start? The job was not started."), err)
				return ExitNoDaemon
			}
			time.Sleep(200 * time.Millisecond)
			continue
		}
		lostSince = time.Time{}
		if r.P.Name() == "linux-pgroup" {
			mi, _ := r.P.Memory()
			j.ClientLimit = mi.ClientLimit
		}
		admitted, err := queue.Join(conn, j, prio, queuedAt, urgent, deadline, onWait)
		switch err {
		case nil:
			j.Unit, j.AdmittedAt, j.Lane = admitted.Unit, admitted.AdmittedAt, admitted.Lane
			j.AdmitAvailMB, j.AdmitUnspentMB = admitted.AdmitAvailMB, admitted.AdmitUnspentMB
			j.AdmitBufferMB, j.Pooled = admitted.AdmitBufferMB, admitted.Pooled
			if admitted.NeedSource != j.NeedSource || admitted.NeedMB != j.NeedMB { // the daemon re-estimated (spec-ramd-go §16.2)
				logx.Event("need_update", logx.F{"job": j.ID, "label": j.Label, "old_need_mb": j.NeedMB, "need_mb": admitted.NeedMB,
					"need_source": admitted.NeedSource})
				j.NeedMB, j.NeedKnown, j.NeedSource, j.NeedRef = admitted.NeedMB, admitted.NeedKnown, admitted.NeedSource, admitted.NeedRef
			}
			waited := time.Since(t0).Seconds()
			logx.Event("admit", logx.F{"job": j.ID, "label": j.Label, "owner": j.Owner, "need_mb": j.NeedMB,
				"avail_mb": j.AdmitAvailMB, "unspent_mb": j.AdmitUnspentMB, "buffer_mb": j.AdmitBufferMB, "pooled": j.Pooled,
				"waited_s": math.Round(waited*10) / 10})
			if j.Pooled { // spec-ramd-go §16.13 item 2
				text := PooledText()
				r.say("%s: %s", j.Label, text)
				r.notify(j, "pooled", text)
			}
			if waited > 2 || notified { // a queued notice was sent (detach promised one): say it started
				r.say(msg.T("等咗 %.0f 秒，而家開始：%s", "waited %.0f s, starting now: %s"), waited, j.Label)
				r.notify(j, "started", fmt.Sprintf(msg.T("排咗 %.0f 秒，而家開始。", "waited %.0f s in the queue, starting now."), waited))
			}
			r.handOff(Handoff{State: "started"})
			r.checkpointNote(j)
			return 0
		case queue.ErrTimeout:
			logx.Event("queue_timeout", logx.F{"job": j.ID, "waited_s": math.Round(time.Since(t0).Seconds()), "reason": lastReason})
			r.say(msg.T("等咗 %.0f 秒都未有位，放棄（exit %d）：%s", "no room after %.0f s, giving up (exit %d): %s"), maxWait, ExitTimeout, lastReason)
			return ExitTimeout
		default: // the daemon went away: join the next one with the same place
			logx.Event("queue_lost_daemon", logx.F{"job": j.ID})
			lostSince = time.Now()
		}
	}
}

// PooledText is the notice for a job admitted on the shared buffer
// (spec-ramd-go §16.13 item 2).
func PooledText() string {
	return msg.T("用公共緩衝先開；如果其他工作升返上去，會先停你（有 --checkpoint --restart 就自動排返隊）",
		"started on the shared buffer; if other jobs grow back, this one is stopped first (with --checkpoint --restart it queues again by itself)")
}

// launch starts j and supervises it until it ends: forwards signals, carries
// out stop requests (ctl/<id>.json), keeps the peak. Returns exit code, peak
// MB, OOM kills, and whether the peak is only a lower bound.
func (r *Runner) launch(j *state.Job) (rc int, peak float64, oomKills int, lowerBound bool) {
	oomAdj := r.C.OOMAdjJob
	if j.Checkpoint {
		oomAdj = r.C.OOMAdjCheckpointJob
	}
	env := os.Environ()
	env = append(env, "RAMROOM_JOB_ID="+j.ID)
	spec := plat.JobSpec{ID: j.ID, Unit: j.Unit, Slice: r.C.Slice, Cmd: j.Cmd, Dir: j.Cwd, Env: env, OOMAdj: oomAdj,
		Self: r.Self, StopWait: int(r.C.JobStopTimeout.Seconds()), Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
		Background: j.Detached}
	if j.Detached {
		spec.Stdin = nil
	}
	tee := newTee(j.Detached) // spec-ramd-go §12.5: read progress from the output in passing
	if tee != nil {
		spec.Stdout, spec.Stderr = tee.wOut, tee.wErr
	}
	oomCounter, _ := r.P.(plat.SelfOOMCounter) // §16.11: kills by the cgroup this supervisor runs in
	var oomBefore int
	oomBeforeOK := false
	if oomCounter != nil {
		oomBefore, oomBeforeOK = oomCounter.SelfOOMKills()
	}
	run, err := r.P.Start(spec)
	if tee != nil {
		tee.started(err == nil)
		defer tee.finish()
	}
	if err != nil {
		r.say(msg.T("開唔到指令 %q：%v", "cannot start %q: %v"), j.Cmd[0], err)
		logx.Event("error", logx.F{"where": "launch", "job": j.ID, "error": err.Error()})
		return 127, j.NeedMB, 0, true
	}
	j.Handle = run.Handle()
	if err := r.S.RegisterRunning(j); err != nil { // the daemon then sees the job without its handle
		logx.Event("error", logx.F{"where": "register_running", "job": j.ID, "error": err.Error()})
	}
	logx.Event("launch", logx.F{"job": j.ID, "handle": j.Handle, "platform": r.P.Name()})

	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, interruptSignals()...)
	defer signal.Stop(sigs)
	done := make(chan int, 1)
	go func() {
		code, _ := run.Wait()
		done <- code
	}()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var stopAsked time.Time
	interrupted := false
	for {
		select {
		case code := <-done:
			peak = math.Max(peak, run.MaxRSSMB())
			res, haveRes := r.S.PopResult(j.ID) // systemd mode: written by `ramroom _exec` inside the scope
			if haveRes {
				if owned, ok := run.(interface{ ResetFailed(string) }); ok {
					defer owned.ResetFailed(res.Invocation)
				}
				if !res.Pending {
					code = res.RC
				}
				if res.PeakMB != nil && *res.PeakMB > peak {
					peak = *res.PeakMB
				}
				oomKills = res.OOMKills
			}
			if cleaner, ok := run.(interface {
				StopLeftovers(plat.Platform, time.Duration) (int, error)
			}); ok {
				defer func() {
					if err := r.S.WriteResult(j.ID, state.Result{RC: rc, PeakMB: &peak, OOMKills: oomKills}); err != nil {
						logx.Event("error", logx.F{"where": "write_result", "job": j.ID, "error": err.Error()})
					}
					n, err := cleaner.StopLeftovers(r.P, r.C.JobStopTimeout)
					if err != nil {
						logx.Event("error", logx.F{"where": "stop_leftovers", "job": j.ID, "error": err.Error()})
					} else if n > 0 {
						logx.Event("leftover_stopped", logx.F{"job": j.ID, "processes": n})
					}
					r.S.PopResult(j.ID)
				}()
			}
			if !haveRes && j.Handle.Mode == "pgroup" && oomCounter != nil {
				after, afterOK := oomCounter.SelfOOMKills()
				_, markedStop := r.S.PeekStopped(j.ID)
				ours := !stopAsked.IsZero() || markedStop || interrupted
				if oom, why := PgroupOOM(code, ours, oomBefore, oomBeforeOK, after, afterOK); why != "" {
					logx.Event("pgroup_kill", logx.F{"job": j.ID, "rc": code, "oom_kill": oom, "why": why,
						"oom_before": oomBefore, "oom_after": after, "events_readable": oomBeforeOK && afterOK})
					if oom {
						oomKills = 1
					}
				}
			}
			if j.Handle.Mode == "systemd" {
				reply, _ := queue.Ask(r.C.SocketFile(), queue.Msg{Op: "working_set_peak", ID: j.ID})
				if sampled, ok := reply.Data.(float64); reply.OK && ok {
					return code, sampled, oomKills, false
				}
			}
			if peak <= 0 {
				return code, j.NeedMB, oomKills, true
			}
			return code, peak, oomKills, false
		case s := <-sigs:
			logx.Event("client_signal", logx.F{"job": j.ID, "signal": s.String()})
			interrupted = true
			run.Interrupt()
		case <-tick.C:
			if u := r.P.Usage(j.Handle); u.OK && !u.WorkingSet {
				peak = math.Max(peak, math.Max(u.CurMB, u.PeakMB))
			}
			if tee != nil {
				tee.report(r.C.SocketFile(), j.ID)
			}
			if c, ok := r.S.PopCtl(j.ID); ok && c.Action == "stop" {
				logx.Event("ctl_stop", logx.F{"job": j.ID, "reason": c.Reason})
				if err := run.Interrupt(); err != nil {
					logx.Event("error", logx.F{"where": "ctl_interrupt", "job": j.ID, "error": err.Error()})
				}
				stopAsked = time.Now()
			}
			if !stopAsked.IsZero() && time.Since(stopAsked) > r.C.JobStopTimeout {
				logx.Event("ctl_force", logx.F{"job": j.ID})
				r.P.Stop(j.Handle, true)
				stopAsked = time.Now()
			}
		}
	}
}

// PgroupOOM: in process-group mode nothing reports an OOM kill, so a job that
// ended by SIGKILL (exit 137) which ramroom did not send (ours = false) is
// taken as one; when memory.events can be read before and after, its
// oom_kill count must have grown (spec-ramd-go §16.11 follow-up). why = ""
// when the exit says nothing about a kill.
func PgroupOOM(rc int, ours bool, before int, beforeOK bool, after int, afterOK bool) (bool, string) {
	if rc != 128+9 {
		return false, ""
	}
	if ours {
		return false, "sigkill_by_ramroom"
	}
	if beforeOK && afterOK {
		if after > before {
			return true, "sigkill_oom_kill_grew"
		}
		return false, "sigkill_oom_kill_same"
	}
	return true, "sigkill_events_unreadable"
}

func interruptSignals() []os.Signal {
	return []os.Signal{os.Interrupt, syscall.SIGTERM, hupSignal}
}

// afterOOM: spec-ramd §3b (11-27). Jobs have no limit of their own, so an OOM
// kill means the kernel ran out of room in the slice and picked this job.
// Decide restart, tell the owner. true = requeue.
func (r *Runner) afterOOM(j *state.Job, ooms, rc int, peak float64) bool {
	maxNeed := r.C.MaxNeedMB()
	newNeed := math.Round(math.Min(math.Max(j.NeedMB, peak), maxNeed))
	r.say(msg.T("%s 喺 %s 冇位嗰陣俾 kernel 殺咗（用到大約 %.0fMB）。", "%s was killed by the kernel when %s ran out of room (it used about %.0f MB)."), j.Label, r.C.Slice, peak)
	why, restart := "", true
	switch {
	case !j.Restart:
		why, restart = msg.T("冇 --restart", "no --restart"), false
	case ooms > r.C.OOMMaxRestarts:
		why, restart = fmt.Sprintf(msg.T("已經俾 kernel 殺咗 %d 次（最多自動重開 %d 次）", "killed by the kernel %d times (restarts at most %d times)"), ooms, r.C.OOMMaxRestarts), false
	case peak > maxNeed:
		why, restart = fmt.Sprintf(msg.T("佢用到 %.0fMB，超過呢部機做得到嘅 %.0fMB", "it used %.0f MB, more than this machine can give (%.0f MB)"), peak, maxNeed), false
	}
	noCkpt := ""
	if !j.Checkpoint {
		noCkpt = msg.T("⚠️ 呢個 job 冇講有存進度（冇 --checkpoint），重開會由頭開始。", "⚠️ this job does not say it saves progress (no --checkpoint), so a restart begins from scratch.")
	}
	var action string
	if restart {
		j.NeedMB, j.NeedKnown, j.NeedSource = newNeed, true, "oom_regrow"
		r.say(msg.T("用 %.0fMB 排返隊頭，夠位自動重開（第 %d/%d 次）。%s", "queued again at the front with %.0f MB; restarts when there is room (%d/%d). %s"), newNeed, ooms, r.C.OOMMaxRestarts, noCkpt)
		logx.Event("oom_restart", logx.F{"job": j.ID, "label": j.Label, "peak_mb": math.Round(peak), "new_need_mb": newNeed,
			"ooms": ooms, "checkpoint": j.Checkpoint, "owner_session": j.OwnerSession})
		action = fmt.Sprintf(msg.T("ramroom 已經自動用 %.0fMB 排返隊頭，夠位就重開（第 %d/%d 次）。", "ramroom queued it again at the front with %.0f MB; it restarts when there is room (%d/%d)."), newNeed, ooms, r.C.OOMMaxRestarts)
	} else {
		r.say(msg.T("唔再自動重開：%s。要再跑就用 --mem %.0fM。%s", "not restarting it: %s. To run it again use --mem %.0fM. %s"), why, newNeed, noCkpt)
		logx.Event("oom_give_up", logx.F{"job": j.ID, "label": j.Label, "peak_mb": math.Round(peak), "suggested_mb": newNeed,
			"ooms": ooms, "reason": why, "owner_session": j.OwnerSession})
		action = fmt.Sprintf(msg.T("ramroom 冇自動重開：%s。要再跑請用 `ramroom run --mem %.0fM ...`。", "ramroom did not restart it: %s. To run it again: `ramroom run --mem %.0fM ...`."), why, newNeed)
	}
	r.notify(j, "oom_killed", fmt.Sprintf(msg.T("俾 kernel 殺咗（用到大約 %.0fMB，exit %d）。%s %s", "killed by the kernel (it used about %.0f MB, exit %d). %s %s"), peak, rc, action,
		strings.TrimSpace(noCkpt)))
	return restart
}
