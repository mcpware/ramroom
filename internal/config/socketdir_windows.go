//go:build windows

package config

import (
	"os"
	"path/filepath"
)

// %TEMP% is already private to the user on Windows.
func shortSocketDir() string { return filepath.Join(os.TempDir(), "ramroom") }

func privateToMe(os.FileInfo) bool { return true }
