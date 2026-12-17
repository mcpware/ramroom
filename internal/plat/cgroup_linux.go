//go:build linux

package plat

import (
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// cgroupMem is what the cgroups ramroom itself runs in allow (spec-ramd-go §16.11).
type cgroupMem struct {
	RoomMB  float64 // smallest memory.max − working set over every limited layer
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
	if !v2 {
		return cgroupMem{}, "cgroup_v1"
	}
	// A sibling outside this process's cgroup namespace can appear as
	// /../other.slice. It cannot be resolved under this mount.
	if !filepath.IsAbs(rel) || strings.Contains(rel+"/", "/../") {
		return cgroupMem{}, "unreadable"
	}
	return limitAt(root, rel, totalMB)
}

func limitAt(root, rel string, totalMB float64) (cgroupMem, string) {
	if _, err := os.Stat(filepath.Join(root, "cgroup.controllers")); err != nil {
		return cgroupMem{}, "cgroup_v1"
	}
	cg := cgroupMem{RoomMB: math.Inf(1), Path: rel}
	dir := filepath.Join(root, filepath.Clean("/"+rel))
	for {
		if max, ok := readInt(filepath.Join(dir, "memory.max")); ok {
			u := cgroupUsage(dir)
			if !u.OK {
				return cgroupMem{}, "unreadable"
			}
			maxMB, curMB := float64(max)/1048576, u.CurMB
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
		return cg, "no_limit"
	}
	return cg, ""
}

// applyCgroup: available = min(MemAvailable, room left under every limit).
func applyCgroup(mi MemInfo, cg cgroupMem) MemInfo {
	mi.AvailMB = math.Min(mi.AvailMB, cg.RoomMB)
	mi.LimitMB = cg.LimitMB
	return mi
}

// cgroupUsage returns the current working set, plus the raw counters for diagnostics.
func cgroupUsage(dir string) Usage {
	current, ok := readInt(filepath.Join(dir, "memory.current"))
	if !ok {
		return Usage{}
	}
	peak, _ := readInt(filepath.Join(dir, "memory.peak"))
	u := Usage{CurMB: float64(current) / 1048576, PeakMB: float64(peak) / 1048576, OK: true}
	data, _ := os.ReadFile(filepath.Join(dir, "memory.stat"))
	for _, line := range strings.Split(string(data), "\n") {
		if value, found := strings.CutPrefix(line, "inactive_file "); found {
			inactive, err := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
			if err == nil {
				u.RawCurrentMB, u.RawPeakMB, u.WorkingSet = u.CurMB, u.PeakMB, true
				u.CurMB = math.Max(0, u.CurMB-float64(inactive)/1048576)
				u.PeakMB = 0 // the kernel peak includes cache
			}
			break
		}
	}
	return u
}

func readMemoryStat(dir string) *MemoryStat {
	b, err := os.ReadFile(filepath.Join(dir, "memory.stat"))
	if err != nil {
		return nil
	}
	var stat MemoryStat
	fields := map[string]*float64{"anon": &stat.AnonMB, "file": &stat.FileMB,
		"inactive_file": &stat.InactiveFileMB, "shmem": &stat.ShmemMB}
	for _, line := range strings.Split(string(b), "\n") {
		key, value, _ := strings.Cut(line, " ")
		if dst := fields[key]; dst != nil {
			n, err := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
			if err != nil {
				return nil
			}
			*dst = float64(n) / 1048576
			delete(fields, key)
			if len(fields) == 0 {
				return &stat
			}
		}
	}
	return nil
}

func (l *linux) JobMemoryStat(unit string) (string, *MemoryStat) {
	dir := l.cgFor(unit)
	return filepath.Base(filepath.Dir(dir)), readMemoryStat(dir)
}

func (l *linux) SliceMemoryStat(slice string) (*float64, *MemoryStat) {
	dir := filepath.Join(l.userCG, slice)
	stat := readMemoryStat(dir)
	n, ok := readInt(filepath.Join(dir, "memory.current"))
	if !ok {
		return nil, stat
	}
	mb := float64(n) / 1048576
	return &mb, stat
}
