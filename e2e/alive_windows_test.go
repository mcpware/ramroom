//go:build e2e && windows

package e2e

import (
	"os"

	"golang.org/x/sys/windows"
)

func alive(p *os.Process) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(p.Pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	return windows.GetExitCodeProcess(h, &code) == nil && code == 259
}

func interrupt(p *os.Process) { p.Kill() }
