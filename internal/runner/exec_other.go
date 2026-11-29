//go:build !linux

package runner

import (
	"os"

	"github.com/mcpware/ramroom/internal/state"
)

// Exec only exists for Linux systemd scopes.
func Exec(s *state.Store, id string, oomAdj int, cmd []string) int {
	os.Stderr.WriteString("ramroom _exec is only used inside Linux systemd scopes\n")
	return 2
}
