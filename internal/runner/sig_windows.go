//go:build windows

package runner

import "os"

// Windows has no SIGHUP; os.Interrupt (Ctrl+C / Ctrl+Break) is the only signal.
var hupSignal = os.Interrupt
