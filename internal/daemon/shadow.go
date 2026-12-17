package daemon

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/mcpware/ramroom/internal/plat"
	"github.com/mcpware/ramroom/internal/sessions"
	"github.com/mcpware/ramroom/internal/state"
)

// checkShadowDirs runs before EnsureDirs, which chmods the output root.
// Resolve existing ancestors even when the private output does not exist yet.
func checkShadowDirs(own, foreign string) error {
	src, err := filepath.Abs(foreign)
	if err != nil {
		return err
	}
	src, err = filepath.EvalSymlinks(src)
	if err != nil {
		return err
	}
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("shadow input %s must be a directory", foreign)
	}
	dst, err := filepath.Abs(own)
	if err != nil {
		return err
	}
	for {
		resolved, err := filepath.EvalSymlinks(dst)
		if err == nil {
			if rel, err := filepath.Rel(src, resolved); err == nil && filepath.IsLocal(rel) {
				return fmt.Errorf("shadow output %s is inside input %s", own, foreign)
			}
			break
		}
		if !os.IsNotExist(err) || filepath.Dir(dst) == dst {
			return err
		}
		dst = filepath.Dir(dst)
	}
	// An existing append target can itself be linked to an input file.
	log := filepath.Join(own, "ramroom-shadow.log")
	fi, err := os.Lstat(log)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("shadow log %s must be a regular file", log)
	}
	return filepath.WalkDir(src, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			// Python can finish a job while we enumerate its records.
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		other, err := entry.Info()
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if os.SameFile(fi, other) {
			return fmt.Errorf("shadow log %s is also input file %s", log, path)
		}
		return nil
	})
}

// Python's usage buckets contain peaks. Its status snapshot supplies current
// MB, unregistered slice units and session eligibility (including holding
// jobs and recent peer activity, whose details are omitted from the summary).
func (d *Daemon) readShadowStatus() {
	var st struct {
		Jobs []struct {
			ID string
			MB float64
		}
		Sessions []struct {
			sessions.Session
			Reapable bool
		}
		SliceUnits []struct {
			plat.SliceUnit
			Started float64 `json:"started_mono"` // Python writes cgroup ctime (epoch seconds)
		} `json:"slice_units"`
	}
	state.ReadJSON(filepath.Join(d.S.ReadDir, "status.json"), &st)
	d.S.ReportedMB = make(map[string]float64, len(st.Jobs))
	for _, j := range st.Jobs {
		d.S.ReportedMB[j.ID] = j.MB
	}
	d.foreignSessions = nil
	for _, s := range st.Sessions {
		if !s.Reapable && s.WhyNot == "" {
			s.WhyNot = "ineligible in observed daemon"
		}
		d.foreignSessions = append(d.foreignSessions, s.Session)
	}
	d.foreignUnits = nil
	for _, u := range st.SliceUnits {
		if u.Started > 0 {
			u.StartedAge = d.nowF() - u.Started
		}
		d.foreignUnits = append(d.foreignUnits, u.SliceUnit)
	}
}

func (d *Daemon) sessions(procs []plat.Proc) []sessions.Session {
	if d.S.ReadDir != "" {
		return d.foreignSessions
	}
	return d.T.List(procs)
}

func (d *Daemon) sliceUnits() []plat.SliceUnit {
	if d.S.ReadDir != "" {
		return d.foreignUnits
	}
	return d.P.SliceUnits(d.C.Slice)
}
