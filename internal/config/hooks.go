package config

import "fmt"

// HookFile holds the config.toml keys of the Claude Code / Codex PreToolUse
// hook (spec-ramd-go §16.5-16.7). Embedded in File, so the keys sit at the top
// level of config.toml.
type HookFile struct {
	// Hint: "on" (default) or "off". On: a line about memory before shell
	// commands when RAM is tight, and subagents refused when it is about to run
	// out (§16.5, §16.7).
	Hint string `toml:"hint,omitempty"`
	// AutoQueue: "off" (default) or "on". On: shell commands whose kind of job
	// used AutoQueueMinMB or more before are rewritten to `ramroom run` (§16.6).
	AutoQueue string `toml:"auto_queue,omitempty"`
}

// HookSettings is the resolved form, embedded in Config.
type HookSettings struct {
	Hint           bool
	AutoQueue      bool
	AutoQueueMinMB float64 // §16.6: same as the "big job" line of spec-ramd §3 item 6
}

func defaultHooks() HookSettings {
	return HookSettings{Hint: true, AutoQueue: false, AutoQueueMinMB: 1024}
}

func (h *HookSettings) apply(f HookFile) error {
	switch f.Hint {
	case "":
	case "on":
		h.Hint = true
	case "off":
		h.Hint = false
	default:
		return fmt.Errorf("config: hint must be \"on\" or \"off\", got %q", f.Hint)
	}
	switch f.AutoQueue {
	case "":
	case "on":
		h.AutoQueue = true
	case "off":
		h.AutoQueue = false
	default:
		return fmt.Errorf("config: auto_queue must be \"on\" or \"off\", got %q", f.AutoQueue)
	}
	return nil
}
