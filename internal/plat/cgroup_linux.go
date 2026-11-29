//go:build linux

package plat

import (
	"math"
	"os"
	"path/filepath"
	"strings"
)

// cgroupMem is what the cgroups ramroom itself runs in allow (spec-ramd-go §16.11).
type cgroupMem struct {
	RoomMB  float64 // smallest memory.max − memory.current over every limited layer
	LimitMB float64 // smallest memory.max below the machine's RAM (0 = none that small)
	Layers  int     // how many layers have a limit
	Path    string  // own cgroup
}

// readCgroupLimit walks from the cgroup named in selfCG (the contents of
// /proc/self/cgroup) up to root and reads every layer's memory.max. A layer
// whose memory.max is "max" (or missing) has no limit. why is "" when at least
// one layer has a limit; otherwise "no_limit", "cgroup_v1" or "unreadable"
// and the caller keeps MemAvailable.
func readCgroupLimit(root string, selfCG []byte, totalMB float64) (cgroupMem, string) {
	if len(strings.TrimSpace(string(selfCG))) == 0 {
		return cgroupMem{}, "unreadable"
	}
	rel, v2 := "", false
	for _, line := range strings.Split(string(selfCG), "\n") {
		if r, ok := strings.CutPrefix(strings.TrimSpace(line), "0::"); ok {
			rel, v2 = r, true
		}
	}
	if _, err := os.Stat(filepath.Join(root, "cgroup.controllers")); !v2 || err != nil {
		return cgroupMem{}, "cgroup_v1"
	}
	cg := cgroupMem{RoomMB: math.Inf(1), Path: rel}
	dir := filepath.Join(root, filepath.Clean("/"+rel))
	for {
		if max, ok := readInt(filepath.Join(dir, "memory.max")); ok {
			cur, ok := readInt(filepath.Join(dir, "memory.current"))
			if !ok {
				return cgroupMem{}, "unreadable"
			}
			maxMB, curMB := float64(max)/1048576, float64(cur)/1048576
			cg.Layers++
			cg.RoomMB = math.Min(cg.RoomMB, math.Max(0, math.Round(maxMB-curMB)))
			if maxMB < totalMB && (cg.LimitMB == 0 || maxMB < cg.LimitMB) {
				cg.LimitMB = math.Round(maxMB)
			}
		}
		if dir == root || len(dir) < len(root) {
			break
		}
		dir = filepath.Dir(dir)
	}
	if cg.Layers == 0 {
		return cgroupMem{}, "no_limit"
	}
	return cg, ""
}

// applyCgroup: available = min(MemAvailable, room left under every limit).
func applyCgroup(mi MemInfo, cg cgroupMem) MemInfo {
	mi.AvailMB = math.Min(mi.AvailMB, cg.RoomMB)
	mi.LimitMB = cg.LimitMB
	return mi
}
