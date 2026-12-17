package daemon

import (
	"github.com/mcpware/ramroom/internal/state"
	"github.com/mcpware/ramroom/internal/testkit"
	"strings"
	"testing"
)

func TestLiveBoard(t *testing.T) {
	e := testkit.New(t)
	for i := 1; i <= 24; i++ {
		if err := e.S.RecordRun(state.HistoryRec{Label: "one\n# unsafe", Variant: "sensitive", T: float64(i), PeakMB: 2}); err != nil {
			t.Fatal(err)
		}
	}
	rows := e.S.RecentExits()
	if len(rows) != 20 || rows[0].T != 24 || rows[19].T != 5 || rows[0].Variant != "" {
		t.Fatal(rows)
	}
	s := Status{Jobs: []map[string]any{{"id": "123", "label": "go|build", "mb": 5, "reserved_mb": 7}}, Queue: []map[string]any{{"id": "456", "need_mb": 8}}}
	b := Board(s, rows)
	if strings.Contains(b, "\n# unsafe") || strings.Contains(b, "sensitive") || !strings.Contains(b, "go_build") || !strings.Contains(b, "456") {
		t.Fatal(b)
	}
}
