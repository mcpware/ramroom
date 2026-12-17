package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/mcpware/ramroom/internal/plat"
)

var rolloutID = regexp.MustCompile("^rollout-.*-([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})[.]jsonl$")

// Only bare local terminals and explicit local resumptions. Shared servers,
// remote clients, wrappers and noninteractive jobs are never candidates.
func localTerminal(p plat.Proc) bool {
	return p.Name == "codex" && p.Start != 0 && !p.Zombie && len(p.Args) > 0 && filepath.Base(p.Args[0]) == "codex" && (len(p.Args) == 1 || len(p.Args) == 3 && p.Args[1] == "resume" && len(p.Args[2]) == 36 && rolloutID.MatchString("rollout-x-"+p.Args[2]+".jsonl"))
}

func completeTail(b []byte) bool {
	b = bytes.TrimSpace(b)
	if i := bytes.LastIndexByte(b, '\n'); i >= 0 {
		b = b[i+1:]
	}
	var row struct {
		Type    string
		Payload struct{ Type string }
	}
	return json.Unmarshal(b, &row) == nil && row.Type == "event_msg" && row.Payload.Type == "task_complete"
}

func (t *Tracker) codexFile(pid int) (string, string, float64) {
	dir := fmt.Sprintf("/proc/%d/fd", pid)
	files, err := os.ReadDir(dir)
	if err != nil {
		return "", "", 0
	}
	var path, id string
	for _, f := range files {
		target, err := os.Readlink(filepath.Join(dir, f.Name()))
		if err != nil {
			return "", "", 0
		}
		m := rolloutID.FindStringSubmatch(filepath.Base(target))
		if m == nil {
			continue
		}
		if path != "" || !strings.HasPrefix(target, filepath.Clean(t.C.CodexSessionsDir)+string(os.PathSeparator)) {
			return "", "", 0
		}
		path, id = target, m[1]
	}
	file, err := os.Open(path)
	if err != nil {
		return "", "", 0
	}
	defer file.Close()
	fi, err := file.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return "", "", 0
	}
	age := t.Now().Sub(fi.ModTime()).Minutes()
	if age < max(65, t.C.SessionIdleMin, t.C.SessionTalkMin) {
		return "", "", 0
	}
	b := make([]byte, min(int64(65536), fi.Size()))
	if _, err = file.ReadAt(b, fi.Size()-int64(len(b))); err != nil || !completeTail(b) {
		return "", "", 0
	}
	return id, path, age
}

// A detached tmux pane with no recent session activity is required in addition
// to the transcript. Timeouts, missing evidence and ambiguous ownership veto.
func (t *Tracker) Codex(procs []plat.Proc) []Session {
	if runtime.GOOS != "linux" || !t.C.ReapIdleCodex || !t.C.Resume {
		return nil
	}
	children := map[int]bool{}
	var candidates []plat.Proc
	for _, p := range procs {
		children[p.PPID] = true
		if localTerminal(p) {
			candidates = append(candidates, p)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, "tmux", "list-panes", "-a", "-F", "#{pane_tty} #{session_attached} #{session_activity} #{pane_id} #{cursor_y} #{session_name}")
	cmd.WaitDelay = 100 * time.Millisecond
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var result []Session
	for _, p := range candidates {
		if children[p.PID] || t.C.NeverStopUnits[t.P.UnitOfPID(p.PID)] {
			continue
		}
		proc := fmt.Sprintf("/proc/%d", p.PID)
		tty, _ := os.Readlink(proc + "/fd/0")
		if !strings.HasPrefix(tty, "/dev/pts/") {
			continue
		}
		cwd, err := os.Readlink(proc + "/cwd")
		if err != nil || InDirs(cwd, t.C.DailyDirs) {
			continue
		}
		id, _, age := t.codexFile(p.PID)
		if id == "" || len(p.Args) == 3 && p.Args[2] != id {
			continue
		}
		for _, line := range strings.Split(string(out), "\n") {
			var pane, target, name string
			var attached, row int
			var last int64
			if n, _ := fmt.Sscan(line, &pane, &attached, &last, &target, &row, &name); n != 6 || pane != tty || attached != 0 || last <= 0 || t.Now().Sub(time.Unix(last, 0)).Minutes() < max(65, t.C.SessionIdleMin, t.C.SessionTalkMin) {
				continue
			}
			// Read only the visible editor tail, never log it. Repeated by
			// CloseCodex so a draft typed since discovery also protects the pane.
			if row < 0 || !strings.HasPrefix(target, "%") {
				continue
			}
			capture := exec.CommandContext(ctx, "tmux", "capture-pane", "-p", "-t", target, "-S", fmt.Sprint(row))
			capture.WaitDelay = 100 * time.Millisecond
			tail, err := capture.Output()
			if err != nil || !emptyComposer(tail) {
				continue
			}
			result = append(result, Session{PID: p.PID, Start: p.Start, SessionID: id, Name: "codex-" + id[:8], Cwd: cwd, Tmux: name, MB: p.RSSMB, Status: "idle", StatusAgeMin: age, TalkAgeMin: age})
			break
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].StatusAgeMin > result[j].StatusAgeMin })
	return result
}

func (t *Tracker) CloseCodex(s Session) error {
	procs, err := t.P.Procs()
	if err != nil {
		return err
	}
	for _, cur := range t.Codex(procs) {
		if s.PID != cur.PID || s.Start != cur.Start || s.SessionID != cur.SessionID {
			continue
		}
		k := Killed{Agent: "codex", T: float64(t.Now().Unix()), SessionID: s.SessionID, Name: s.Name, Cwd: s.Cwd, Tmux: s.Tmux, PID: s.PID, MB: s.MB, StatusAgeMin: s.StatusAgeMin, TalkAgeMin: s.TalkAgeMin, Reason: "idle detached Codex", Signal: "TERM"}
		if err := t.appendKilled(k); err != nil {
			return err
		}
		if err := t.P.StopProc(cur.PID, cur.Start, false); err != nil {
			k.Resumed = true
			_ = t.appendKilled(k)
			return err
		}
		return nil
	}
	return fmt.Errorf("Codex session no longer idle")
}

// Only a bare prompt and blank lines up to a recognized status footer are
// evidence of an empty editor. Unknown layouts and placeholders are skipped.
func emptyComposer(tail []byte) bool {
	lines := bytes.Split(tail, []byte("\n"))
	if len(lines) < 2 || string(bytes.TrimSpace(lines[0])) != "›" {
		return false
	}
	for _, line := range lines[1:] {
		text := string(bytes.TrimSpace(line))
		if text == "" {
			continue
		}
		return text == "? for shortcuts" || strings.HasPrefix(text, "? for shortcuts  ")
	}
	return false
}
