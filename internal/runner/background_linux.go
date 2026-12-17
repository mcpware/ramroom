package runner

import (
	"fmt"
	"os"

	"github.com/mcpware/ramroom/internal/msg"
	"golang.org/x/sys/unix"
)

// Only probe the local state volume. A client-supplied directory could point
// at a stalled network mount and block the queue for everyone.
func (a *Admitter) BackgroundWait() string {
	if a.C.BackgroundCPU > 0 {
		data, err := os.ReadFile("/proc/pressure/cpu")
		if why := cpuWait(data, err, a.C.BackgroundCPU); why != "" {
			return why
		}
	}
	if a.C.BackgroundDisk > 0 {
		var st unix.Statfs_t
		if err := unix.Statfs(a.C.StateDir, &st); err != nil {
			return msg.T("讀唔到硬碟剩餘空間", "cannot read free disk space")
		}
		free := float64(st.Bavail) * float64(st.Bsize) / (1024 * 1024)
		if free < a.C.BackgroundDisk {
			return fmt.Sprintf(msg.T("狀態目錄所在磁碟只剩 %.0f MiB，要留 %.0f MiB", "state volume has %.0f MiB free, need %.0f MiB"), free, a.C.BackgroundDisk)
		}
	}
	return ""
}

func cpuWait(data []byte, err error, limit float64) string {
	var psi float64
	if n, _ := fmt.Sscanf(string(data), "some avg10=%f", &psi); err != nil || n != 1 || !(psi >= 0 && psi <= 100) {
		return msg.T("讀唔到 CPU 壓力", "cannot read CPU pressure")
	}
	if psi >= limit {
		return fmt.Sprintf(msg.T("CPU 繁忙，背景工作等候中 (%.1f%%)", "CPU busy, background work waiting (%.1f%%)"), psi)
	}
	return ""
}
