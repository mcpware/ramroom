//go:build windows

package plat

import (
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Event 2004, Resource-Exhaustion-Detector: "Windows successfully diagnosed a
// low virtual memory condition. The following programs consumed the most
// virtual memory: chrome.exe (1234) consumed 123456789 bytes, …"
var (
	winDateRE = regexp.MustCompile(`(?m)^\s*Date:\s*(\S+)`)
	winTopRE  = regexp.MustCompile(`([^\s,:]+\.exe) \((\d+)\) consumed (\d+) bytes`)
)

// OOMEvents reads Event ID 2004 from the System log with wevtutil (spec-ramd-go §6.5).
func (w *win) OOMEvents(since time.Time) ([]OOMEvent, error) {
	ms := time.Since(since).Milliseconds()
	q := fmt.Sprintf("*[System[(EventID=2004) and TimeCreated[timediff(@SystemTime) <= %d]]]", ms)
	out, err := exec.Command("wevtutil", "qe", "System", "/q:"+q, "/f:text").Output()
	if err != nil {
		return nil, fmt.Errorf("wevtutil: %w", err)
	}
	return parseWinLowMemory(string(out)), nil
}

func parseWinLowMemory(out string) []OOMEvent {
	var ev []OOMEvent
	for _, rec := range strings.Split(out, "Event[")[1:] {
		dm := winDateRE.FindStringSubmatch(rec)
		if dm == nil {
			continue
		}
		t, err := time.Parse("2006-01-02T15:04:05.000", strings.TrimSuffix(dm[1], "Z"))
		if err != nil {
			t, _ = time.Parse(time.RFC3339Nano, dm[1])
		}
		e := OOMEvent{T: t, Kind: "low-memory"}
		if m := winTopRE.FindStringSubmatch(rec); m != nil {
			e.Proc = m[1]
			e.PID, _ = strconv.Atoi(m[2])
			b, _ := strconv.ParseFloat(m[3], 64)
			e.MB = b / (1 << 20)
		}
		ev = append(ev, e)
	}
	return ev
}
