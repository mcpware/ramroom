package daemon

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mcpware/ramroom/internal/queue"
	"github.com/mcpware/ramroom/internal/testkit"
)

// spec-ramd-go §12.3: messages expire after a day into the archive; notes of
// sessions that are gone are dropped; idle notes turn stale.
func TestCoordExpiry(t *testing.T) {
	e := testkit.New(t)
	e.C.Coord = true
	d := newD(e)
	say := func(sess, text string) {
		if r := d.coordOp(queue.Msg{Op: "say", Data: CoordWho{Owner: sess, Session: sess, Text: text}}); !r.OK {
			t.Fatal(r.Text)
		}
	}
	d.coordOp(queue.Msg{Op: "note", Data: CoordWho{Owner: "a", Session: "S-a", Text: "testing"}})
	d.coordOp(queue.Msg{Op: "note", Data: CoordWho{Owner: "b", Session: "S-b", Text: "building"}})
	say("S-a", "old message")
	e.Now = e.Now.Add(25 * time.Hour)
	say("S-b", "new message")
	d.coordHousekeep(map[string]bool{"S-b": true}, map[string]bool{}) // S-a is gone
	if len(d.coord.msgs) != 1 || d.coord.msgs[0].Text != "new message" {
		t.Fatalf("messages %v", d.coord.msgs)
	}
	if _, ok := d.coord.notes["S-a"]; ok {
		t.Fatal("note of a gone session kept")
	}
	if !d.coord.notes["S-b"].Stale {
		t.Fatal("a note untouched for 25 h should be stale")
	}
	b, _ := os.ReadFile(e.C.CoordArchive())
	if !strings.Contains(string(b), "old message") || !strings.Contains(string(b), `"testing"`) {
		t.Fatalf("archive: %s", b)
	}
}

func TestCoordOffWritesNothing(t *testing.T) {
	e := testkit.New(t)
	d := newD(e)
	if r := d.coordOp(queue.Msg{Op: "note", Data: CoordWho{Owner: "a", Text: "x"}}); r.OK {
		t.Fatal("coord is off by default")
	}
	d.coordHousekeep(map[string]bool{}, map[string]bool{})
	if _, err := os.Stat(e.C.CoordArchive()); err == nil {
		t.Fatal("archive written while off")
	}
}
