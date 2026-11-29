package sessions

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/mcpware/ramroom/internal/config"
	"github.com/mcpware/ramroom/internal/plat"
)

func ent(t *testing.T, js string) *entry {
	var e entry
	if err := json.Unmarshal([]byte(js), &e); err != nil {
		t.Fatal(err)
	}
	return &e
}

func TestPeerAndHuman(t *testing.T) {
	peer := []string{
		`{"type":"user","message":{"content":"<cross-session-message from=x>hi</cross-session-message>"}}`,
		`{"type":"user","message":{"content":[{"type":"text","text":"<agent-message from=a>r</agent-message>"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"SendMessage","input":{}}]}}`,
	}
	for _, js := range peer {
		if !IsPeer(ent(t, js)) {
			t.Errorf("peer: %s", js)
		}
	}
	for _, js := range []string{`{"type":"user","message":{"content":"plain words"}}`,
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash"}]}}`} {
		if IsPeer(ent(t, js)) {
			t.Errorf("not peer: %s", js)
		}
	}
	human := `{"type":"user","message":{"content":"plain words"}}`
	if !IsHuman(ent(t, human)) {
		t.Error("typed message is human")
	}
	for _, js := range []string{`{"type":"user","toolUseResult":{},"message":{"content":"x"}}`,
		`{"type":"user","isMeta":true,"message":{"content":"x"}}`,
		`{"type":"user","message":{"content":"<system-reminder>x"}}`,
		`{"type":"user","origin":{"kind":"peer"},"message":{"content":"x"}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","content":"x"}]}}`} {
		if IsHuman(ent(t, js)) {
			t.Errorf("not human: %s", js)
		}
	}
}

func TestReapable(t *testing.T) {
	c := config.ForTest(t.TempDir())
	tr := NewTracker(c, plat.NewFake())
	base := Session{Status: "idle", StatusAgeMin: 300, TalkAgeMin: 900}
	if tr.Reapable(base) != "" {
		t.Fatal("idle and quiet is reapable")
	}
	p := 30.0
	s := base
	s.PeerAgeMin = &p
	if tr.Reapable(s) == "" {
		t.Fatal("recent peer traffic blocks")
	}
	p2 := c.SessionPeerMin + 1
	s.PeerAgeMin = &p2
	if tr.Reapable(s) != "" {
		t.Fatal("old peer traffic does not block")
	}
	for _, mod := range []func(*Session){
		func(s *Session) { s.Status = "busy" },
		func(s *Session) { s.StatusAgeMin = 10 },
		func(s *Session) { s.TalkAgeMin = 10 },
		func(s *Session) { s.Holding = []string{"bash run.sh"} },
	} {
		x := base
		mod(&x)
		if tr.Reapable(x) == "" {
			t.Errorf("should not be reapable: %+v", x)
		}
	}
}

func TestScanRecordsLastPeerAndIncremental(t *testing.T) {
	c := config.ForTest(t.TempDir())
	tr := NewTracker(c, plat.NewFake())
	p := filepath.Join(t.TempDir(), "s.jsonl")
	rows := `{"type":"user","timestamp":"2026-11-21T10:00:00Z","message":{"content":"hello"}}
{"type":"user","timestamp":"2026-11-21T12:00:00Z","message":{"content":"<cross-session-message from=e6>go</cross-session-message>"}}
`
	os.WriteFile(p, []byte(rows), 0o600)
	h, pe := tr.lastTalk(p)
	if h == 0 || pe == 0 || pe <= h {
		t.Fatalf("human %v peer %v", h, pe)
	}
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"type":"user","timestamp":"2026-11-21T13:00:00Z","message":{"content":"later"}}` + "\n" +
		`{"type":"user","timestamp":"2026-11-21T14:00:00Z","message":{"content":"half`) // incomplete line
	f.Close()
	h2, _ := tr.lastTalk(p)
	if h2 <= h || h2 != parseTS("2026-11-21T13:00:00Z") {
		t.Fatalf("incremental read: %v", h2)
	}
}

func TestResumeArgv(t *testing.T) {
	rc := true
	k := Killed{SessionID: "abc", RemoteControl: &rc, RCName: "研究"}
	got := ResumeArgv(k)
	want := []string{"claude", "--resume", "abc", "--remote-control", "研究", "--permission-mode", "bypassPermissions"}
	if len(got) != len(want) {
		t.Fatalf("%v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%v", got)
		}
	}
	no := false
	k.RemoteControl = &no
	if g := ResumeArgv(k); len(g) != 5 {
		t.Fatalf("no remote control: %v", g)
	}
}
