//go:build linux

package plat

import (
	"bufio"
	"bytes"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"time"
)

// "kernel: Out of memory: Killed process 629803 (claude) total-vm:…, anon-rss:325292kB, …"
// "kernel: Memory cgroup out of memory: Killed process 2714521 (python3) …"
var oomLineRE = regexp.MustCompile(`^(\S+) .*kernel: (Memory cgroup out of memory|Out of memory): Killed process (\d+) \(([^)]*)\).*?anon-rss:(\d+)kB`)

// OOMEvents reads the kernel log through journalctl (spec-ramd-go §6.5).
func (l *linux) OOMEvents(since time.Time) ([]OOMEvent, error) {
	out, err := exec.Command("journalctl", "-k", "--no-pager", "-o", "short-iso",
		"--since", since.Format("2006-01-02 15:04:05")).Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
			return nil, fmt.Errorf("journalctl: %v: %s", err, bytes.TrimSpace(ee.Stderr))
		}
		return nil, fmt.Errorf("journalctl: %w", err)
	}
	return parseKernelOOM(out), nil
}

func parseKernelOOM(out []byte) []OOMEvent {
	var ev []OOMEvent
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 1<<16), 1<<22)
	for sc.Scan() {
		m := oomLineRE.FindSubmatch(sc.Bytes())
		if m == nil {
			continue
		}
		t, err := time.Parse("2006-01-02T15:04:05-0700", string(m[1]))
		if err != nil {
			continue
		}
		pid, _ := strconv.Atoi(string(m[3]))
		kb, _ := strconv.ParseFloat(string(m[5]), 64)
		kind := "machine"
		if string(m[2]) == "Memory cgroup out of memory" {
			kind = "limit"
		}
		ev = append(ev, OOMEvent{T: t, Proc: string(m[4]), PID: pid, MB: kb / 1024, Kind: kind})
	}
	return ev
}
