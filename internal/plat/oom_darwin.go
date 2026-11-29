//go:build darwin

package plat

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var jetsamLargestRE = regexp.MustCompile(`"largestProcess"\s*:\s*"([^"]+)"`)

// OOMEvents lists macOS JetsamEvent reports (the kernel's memory-pressure
// kills) in /Library/Logs/DiagnosticReports, which a normal user can read
// (spec-ramd-go §6.5; checked on a Mac 2026-11-28, which had none). `log show`
// was not used: one 21-day query took over 2 minutes there. The report's
// "largestProcess" field is read if present; its exact format was not seen yet.
func (d *darwin) OOMEvents(since time.Time) ([]OOMEvent, error) {
	dir := "/Library/Logs/DiagnosticReports"
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var ev []OOMEvent
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), "JetsamEvent") {
			continue
		}
		fi, err := e.Info()
		if err != nil || fi.ModTime().Before(since) {
			continue
		}
		o := OOMEvent{T: fi.ModTime(), Kind: "machine"}
		if b, err := os.ReadFile(filepath.Join(dir, e.Name())); err == nil {
			if m := jetsamLargestRE.FindSubmatch(b); m != nil {
				o.Proc = string(m[1])
			}
		}
		ev = append(ev, o)
	}
	return ev, nil
}
