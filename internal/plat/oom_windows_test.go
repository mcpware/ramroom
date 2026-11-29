//go:build windows

package plat

import "testing"

// Shape of `wevtutil qe System /f:text` for Event 2004 (written from the
// documented message; the Windows test machine had no such event on 2026-11-28 to copy).
func TestParseWinLowMemory(t *testing.T) {
	out := `Event[0]:
  Log Name: System
  Source: Microsoft-Windows-Resource-Exhaustion-Detector
  Date: 2026-11-20T10:00:00.000
  Event ID: 2004
  Description:
Windows successfully diagnosed a low virtual memory condition. The following programs consumed the most virtual memory: python.exe (4321) consumed 9663676416 bytes, chrome.exe (1234) consumed 1073741824 bytes, and Code.exe (99) consumed 536870912 bytes.
`
	ev := parseWinLowMemory(out)
	if len(ev) != 1 || ev[0].Proc != "python.exe" || ev[0].PID != 4321 || int(ev[0].MB) != 9216 || ev[0].Kind != "low-memory" {
		t.Fatalf("%+v", ev)
	}
	if ev[0].T.Format("2006-01-02 15:04") != "2026-11-20 10:00" {
		t.Errorf("time %v", ev[0].T)
	}
}
