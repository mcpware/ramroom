package daemon

import (
	"fmt"
	"github.com/mcpware/ramroom/internal/state"
	"strings"
	"time"
	"unicode"
)

// Plain text inside an indented Markdown block. Never interpolate commands,
// session text or Markdown supplied by a caller.
func cell(v any) string {
	var b strings.Builder
	for i, r := range fmt.Sprint(v) {
		if i >= 96 {
			break
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("._-@", r) {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func Board(s Status, finished []state.HistoryRec) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Ramroom · %s UTC\n\n    Available %.0f / %.0f MiB    Swap free %.0f MiB    %s %.2f\n", time.Unix(int64(s.T), 0).UTC().Format("2006-01-02 15:04:05"), s.AvailMB, s.TotalMB, s.SwapFreeMB, s.PressName, s.Pressure)
	fmt.Fprintf(&b, "    Held for running jobs %.0f MiB beyond current usage\n", s.BufferMB)
	fmt.Fprintf(&b, "\n## Running (%d)\n\n    ID          Used MiB  Reserved MiB  Owner / job\n", len(s.Jobs))
	for _, j := range s.Jobs {
		fmt.Fprintf(&b, "    %-10s %9v %13v  %s / %s\n", cell(j["id"]), j["mb"], j["reserved_mb"], cell(j["owner"]), cell(j["label"]))
	}
	fmt.Fprintf(&b, "\n## Queue (%d)\n\n", len(s.Queue))
	for i, j := range s.Queue {
		fmt.Fprintf(&b, "    %d. %s  %v MiB  %s / %s\n", i+1, cell(j["id"]), j["need_mb"], cell(j["owner"]), cell(j["label"]))
	}
	fmt.Fprintf(&b, "\n## Unregistered scopes (%d)\n\n", len(s.Strays))
	for _, u := range s.Strays {
		fmt.Fprintf(&b, "    %.0f MiB  %s\n", u.MB, cell(u.Unit))
	}
	fmt.Fprint(&b, "\n## Recent exits\n\n    UTC                 Exit   Peak MiB  Owner / job\n")
	for _, r := range finished {
		fmt.Fprintf(&b, "    %s %4d %10.0f  %s / %s\n", time.Unix(int64(r.T), 0).UTC().Format("2006-01-02 15:04:05"), r.RC, r.PeakMB, cell(r.Owner), cell(r.Label))
	}
	return b.String()
}
