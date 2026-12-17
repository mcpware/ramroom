package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mcpware/ramroom/internal/daemon"
	"github.com/mcpware/ramroom/internal/events"
	"github.com/mcpware/ramroom/internal/msg"
	"github.com/mcpware/ramroom/internal/plat"
	"github.com/mcpware/ramroom/internal/state"
	"github.com/mcpware/ramroom/internal/testkit"
)

func TestStatusCompactAndAll(t *testing.T) {
	e := testkit.New(t)
	msg.SetLang("en")
	t.Cleanup(func() { msg.SetLang("yue") })
	e.C.NoAutostart = true
	now := time.Now()
	st := daemon.Status{Strays: []plat.SliceUnit{{Unit: "ramroom-stray.scope", MB: 33}}, Recent: []daemon.Action{{At: float64(now.Unix()), Target: "recent-stop"}, {At: float64(now.Add(-48 * time.Hour).Unix()), Target: "old-stop"}}, Runaway: map[string]string{"runaway-example": "growing"}}
	if err := state.WriteJSON(e.C.StatusFile(), st); err != nil {
		t.Fatal(err)
	}
	var rows strings.Builder
	for i := 0; i < 74; i++ {
		ts := now.Add(-time.Duration(i+1) * time.Hour)
		if i == 73 {
			ts = now.Add(-8 * 24 * time.Hour)
		}
		fmt.Fprintf(&rows, "{\"sessionId\":\"s%d\",\"name\":\"session-%02d\",\"t\":%d}\n", i, i, ts.Unix())
	}
	if err := os.WriteFile(e.C.KilledFile(), []byte(rows.String()), 0600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "project")
	e.C.ClaudeProjectsDir = filepath.Dir(dir)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "s0.jsonl"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, ev := range []events.Event{{Session: "owner", Text: "owned-notice"}, {Text: "ownerless-notice"}} {
		if err := events.Append(e.C.EventsFile(), ev); err != nil {
			t.Fatal(err)
		}
	}
	for _, all := range []bool{false, true} {
		f, err := os.CreateTemp(t.TempDir(), "output")
		if err != nil {
			t.Fatal(err)
		}
		args := []string{}
		if all {
			args = append(args, "--all")
		}
		old := os.Stdout
		os.Stdout = f
		rc := cmdStatus(e.C, e.F, args)
		os.Stdout = old
		f.Close()
		b, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		out := string(b)
		if rc != 0 || strings.Contains(out, "ownerless-notice") || strings.Contains(out, "session-00") {
			t.Fatal(out)
		}
		for _, v := range []string{"session-01", "session-05", "recent-stop", now.Format("2006-01-02"), "ramroom-stray.scope"} {
			if !strings.Contains(out, v) {
				t.Fatalf("missing %s in %s", v, out)
			}
		}
		for _, v := range []string{"session-06", "session-73", "old-stop", "owned-notice", "runaway-example"} {
			if strings.Contains(out, v) != all {
				t.Fatal(v, out)
			}
		}
		if !all && (strings.Count(out, "\n") > 40 || !strings.Contains(out, "still to reopen: 72")) {
			t.Fatal(out)
		}
	}
}
