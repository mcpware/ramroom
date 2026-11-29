package config

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

// spec-ramd-go §16.5-16.7: hint defaults on, auto_queue defaults off,
// AutoQueueMinMB 1024; bad values are refused.
func TestHookSettings(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "config.toml")
	t.Setenv("RAMROOM_CONFIG", f)
	t.Setenv("RAMROOM_STATE_DIR", dir)
	c, err := Load(30720)
	if err != nil || !c.Hint || c.AutoQueue || c.AutoQueueMinMB != 1024 {
		t.Fatalf("defaults: %v hint=%v auto=%v min=%v", err, c.Hint, c.AutoQueue, c.AutoQueueMinMB)
	}
	os.WriteFile(f, []byte("hint = \"off\"\nauto_queue = \"on\"\n"), 0o600)
	c, err = Load(30720)
	if err != nil || c.Hint || !c.AutoQueue {
		t.Fatalf("off/on: %v hint=%v auto=%v", err, c.Hint, c.AutoQueue)
	}
	os.WriteFile(f, []byte("hint = \"maybe\"\n"), 0o600)
	if _, err = Load(30720); err == nil || !strings.Contains(err.Error(), "hint") {
		t.Fatalf("bad hint should be refused, got %v", err)
	}
	os.WriteFile(f, []byte("auto_queue = \"yes\"\n"), 0o600)
	if _, err = Load(30720); err == nil || !strings.Contains(err.Error(), "auto_queue") {
		t.Fatalf("bad auto_queue should be refused, got %v", err)
	}
}

// `ramroom setup` writes File with the TOML encoder: the two keys come out at
// the top level and unset ones are left out.
func TestHookSettingsEncode(t *testing.T) {
	var b bytes.Buffer
	if err := toml.NewEncoder(&b).Encode(File{HookFile: HookFile{AutoQueue: "on"}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "auto_queue = \"on\"") || strings.Contains(b.String(), "hint") {
		t.Fatalf("encoded: %q", b.String())
	}
}
