//go:build linux && e2e

package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func scopeEnv(t *testing.T) (*env, string) {
	if os.Getenv("RAMROOM_NO_SYSTEMD") == "1" {
		t.Skip("requires a systemd scope")
	}
	if _, err := os.Stat(fmt.Sprintf("/sys/fs/cgroup/user.slice/user-%d.slice/user@%d.service", os.Getuid(), os.Getuid())); os.IsNotExist(err) {
		t.Skip("no systemd user manager")
	}
	e := newEnv(t, "")
	slice := fmt.Sprintf("ramroomtest%d.slice", os.Getpid())
	path := filepath.Join(e.dir, "config.toml")
	cfg, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte(strings.Replace(string(cfg), "ramroomtest.slice", slice, 1)), 0600); err != nil {
		t.Fatal(err)
	}
	e.vars = append(e.vars, "RAMROOM_TEST_JOB_STOP_TIMEOUT_S=1")
	t.Cleanup(func() {
		b, _ := os.ReadFile(filepath.Join(e.dir, "scope"))
		cg := strings.TrimSpace(string(b))
		unit := filepath.Base(cg)
		if filepath.Base(filepath.Dir(cg)) == slice && strings.HasPrefix(unit, "ramroom-") && strings.HasSuffix(unit, ".scope") {
			exec.Command("systemctl", "--user", "stop", unit).Run()
			exec.Command("systemctl", "--user", "reset-failed", unit).Run()
			exec.Command("systemctl", "--user", "stop", slice).Run()
		}
	})
	return e, slice
}

// Each case launches its own scope. Only the test scope is inspected or cleaned.
func TestScopeLeftovers(t *testing.T) {
	for _, tc := range []struct {
		name, worker string
		failed       bool
	}{{"sleep", "touch ready; exec sleep 600", false}, {"reset_failed", "trap '' TERM; touch ready; exec sleep 600", true}} {
		t.Run(tc.name, func(t *testing.T) {
			e, slice := scopeEnv(t)
			// Save the real scope name so cleanup only touches our own worker.
			script := "cat /proc/self/cgroup > scope; (" + tc.worker + ") & while [ ! -e ready ]; do sleep 0.01; done; exit 23"
			out, rc := e.run(nil, "run", "--", "sh", "-c", script)
			if rc != 23 {
				t.Fatalf("rc %d: %s", rc, out)
			}
			b, err := os.ReadFile(filepath.Join(e.dir, "scope"))
			if err != nil {
				t.Fatal(err)
			}
			cg := strings.TrimSpace(string(b))
			unit := filepath.Base(cg)
			if filepath.Base(filepath.Dir(cg)) != slice {
				t.Fatalf("expected test scope: %s", cg)
			}
			if len(e.events("leftover_stopped")) == 0 {
				t.Fatal("missing leftover_stopped", e.log())
			}
			waitFor(t, "scope removed", 10*time.Second, func() bool {
				out, err := exec.Command("systemctl", "--user", "list-units", "--all", "--plain", "--no-legend", unit).Output()
				return err == nil && !strings.Contains(string(out), unit)
			})
			if tc.failed {
				rows := e.events("reset_failed")
				if len(rows) != 1 || rows[0]["Result"] != "timeout" {
					t.Fatal("missing failed scope result", rows)
				}
			}
		})
	}
}

func TestPgroupLeftovers(t *testing.T) {
	e := newEnv(t, "")
	e.vars = append(e.vars, "RAMROOM_NO_SYSTEMD=1", "RAMROOM_TEST_JOB_STOP_TIMEOUT_S=1")
	out, rc := e.run(nil, "run", "--", "sh", "-c", "sleep 600 & echo $! > child; exit 23")
	if rc != 23 {
		t.Fatal(rc, out)
	}
	b, err := os.ReadFile(filepath.Join(e.dir, "child"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	// The test child can remain a zombie until its new parent reaps it.
	waitFor(t, "process group terminated", 5*time.Second, func() bool {
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		return os.IsNotExist(err) || strings.Contains(string(b), ") Z ")
	})
	if len(e.events("leftover_stopped")) != 1 {
		t.Fatal(e.log())
	}
}

func TestUnregisteredScopeAfterClientKill(t *testing.T) {
	e, slice := scopeEnv(t)
	e.vars = append(e.vars, "RAMROOM_TEST_HOUSEKEEP_S=1")
	client := e.cmd(nil, "run", "--", "sh", "-c", "cat /proc/self/cgroup > scope; exec sleep 600")
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if client.ProcessState == nil {
			client.Process.Kill()
			client.Wait()
		}
	}()
	var unit string
	waitFor(t, "worker in its test scope", 10*time.Second, func() bool {
		b, _ := os.ReadFile(filepath.Join(e.dir, "scope"))
		cg := strings.TrimSpace(string(b))
		unit = filepath.Base(cg)
		return filepath.Base(filepath.Dir(cg)) == slice
	})
	// §18.4 applies when the unit has no registration. A surviving registration
	// belongs to the separate orphan-supervisor rule in §2.3.
	records, err := filepath.Glob(filepath.Join(e.dir, "state", "running", "*.json"))
	if err != nil || len(records) != 1 {
		t.Fatal(records, err)
	}
	if err = os.Remove(records[0]); err != nil {
		t.Fatal(err)
	}
	if err = client.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	client.Wait()
	waitFor(t, "unregistered unit in status", 10*time.Second, func() bool {
		out, rc := e.run(nil, "status")
		return rc == 0 && strings.Contains(out, "stray unit: "+unit) && len(e.events("stray_unit")) > 0
	})
	if err := exec.Command("systemctl", "--user", "is-active", "--quiet", unit).Run(); err != nil {
		t.Fatal("daemon stopped stray unit", err)
	}
	// Exercise the explicit operator action for this test scope.
	if out, rc := e.run(nil, "stop", unit); rc != 0 {
		t.Fatal(rc, out)
	}
}
