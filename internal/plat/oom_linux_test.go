//go:build linux

package plat

import "testing"

// Real lines from the laptop's kernel log (2026-11-19 and 11-23).
func TestParseKernelOOM(t *testing.T) {
	out := []byte(`2026-11-19T22:11:45-0700 host kernel: Memory cgroup out of memory: Killed process 2714521 (python3) total-vm:47332kB, anon-rss:19480kB, file-rss:9728kB, shmem-rss:0kB, UID:1000 pgtables:128kB oom_score_adj:500
2026-11-23T05:06:51-0700 host kernel: Out of memory: Killed process 629803 (claude) total-vm:5681080kB, anon-rss:325292kB, file-rss:612kB, shmem-rss:0kB, UID:1000 pgtables:2260kB oom_score_adj:800
2026-11-23T05:06:52-0700 host kernel: some other kernel line
`)
	ev := parseKernelOOM(out)
	if len(ev) != 2 {
		t.Fatalf("got %d events: %+v", len(ev), ev)
	}
	if ev[0].Kind != "limit" || ev[0].Proc != "python3" || ev[0].PID != 2714521 {
		t.Errorf("cgroup line: %+v", ev[0])
	}
	if ev[1].Kind != "machine" || ev[1].Proc != "claude" || int(ev[1].MB) != 317 || ev[1].T.UTC().Format("15:04:05") != "12:06:51" {
		t.Errorf("machine line: %+v", ev[1])
	}
}
