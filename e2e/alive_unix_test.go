//go:build e2e && !windows

package e2e

import (
	"os"
	"syscall"
)

func alive(p *os.Process) bool { return p.Signal(syscall.Signal(0)) == nil }

func interrupt(p *os.Process) { p.Signal(os.Interrupt) }
