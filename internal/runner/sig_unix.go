//go:build !windows

package runner

import "syscall"

var hupSignal = syscall.SIGHUP
