package plat

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestControlTimeout(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte("#!/bin/sh\nexec /bin/sleep 10\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	start := time.Now()
	if _, err := userControl("is-active", "test.service"); err == nil || time.Since(start) > 3*time.Second {
		t.Fatal("unbounded systemctl", err)
	}
}
