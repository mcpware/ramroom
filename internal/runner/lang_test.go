package runner

import (
	"strings"
	"testing"

	"github.com/mcpware/ramroom/internal/msg"
	"github.com/mcpware/ramroom/internal/testkit"
)

// spec-ramd-go §6 language: English unless the user chose Cantonese.
func TestLanguage(t *testing.T) {
	e := testkit.New(t)
	e.F.Mem.AvailMB = 1000
	a := admitter(e)
	msg.SetLang("en")
	defer msg.SetLang("yue")
	if r := a.TryAdmit(job(2000, true)); !strings.HasPrefix(r, "not enough RAM: 1000 MB free") {
		t.Fatalf("english: %q", r)
	}
	msg.SetLang("yue")
	if r := a.TryAdmit(job(2000, true)); !strings.HasPrefix(r, "RAM 唔夠：可用 1000MB") {
		t.Fatalf("cantonese: %q", r)
	}
}
