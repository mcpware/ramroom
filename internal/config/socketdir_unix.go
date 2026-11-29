//go:build !windows

package config

import (
	"fmt"
	"os"
	"syscall"
)

func shortSocketDir() string { return fmt.Sprintf("/tmp/ramroom-%d", os.Getuid()) }

// privateToMe: owned by this user and closed to everyone else.
func privateToMe(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid() && fi.Mode().Perm()&0o077 == 0
}
