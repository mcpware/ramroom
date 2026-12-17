package sessions

import (
	"github.com/mcpware/ramroom/internal/plat"
	"strings"
	"testing"
)

func TestCodexEligibility(t *testing.T) {
	id := "00000000-0000-0000-0000-000000000001"
	for _, cmd := range []string{"codex app-server", "codex exec resume", "codex --remote unix://", "codex mcp-server", "node codex", "codex resume --last"} {
		if localTerminal(plat.Proc{Name: "codex", Start: 1, Args: strings.Fields(cmd)}) {
			t.Fatal(cmd)
		}
	}
	if !localTerminal(plat.Proc{Name: "codex", Start: 1, Args: []string{"codex", "resume", id}}) {
		t.Fatal("local resume")
	}
	if got := strings.Join(ResumeArgv(Killed{Agent: "codex", SessionID: id}), " "); got != "codex resume "+id {
		t.Fatal(got)
	}
	if !completeTail([]byte(`{"type":"event_msg","payload":{"type":"task_complete"}}`)) || completeTail([]byte(`{"type":"event_msg","payload":{"type":"task_started"}}`)) || completeTail([]byte("broken")) {
		t.Fatal("unsafe tail")
	}
}

func TestDraftGuard(t *testing.T) {
	for _, text := range []string{"", "› draft\n? for shortcuts", "›\nsecond line\n? for shortcuts", "›\nunknown", "›\n"} {
		if emptyComposer([]byte(text)) {
			t.Fatalf("accepted uncertain input %q", text)
		}
	}
	if !emptyComposer([]byte(" ›  \n\n  ? for shortcuts\n")) {
		t.Fatal("empty prompt")
	}
}
