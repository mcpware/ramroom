package main

import (
	"testing"
	"time"

	"github.com/mcpware/ramroom/internal/testkit"
)

// QA #13: empty, short or ambiguous ids pick nothing.
func TestFindJob(t *testing.T) {
	e := testkit.New(t)
	e.Running("abcd1111", 100, 10, 10, time.Minute, nil)
	e.Running("abcd2222", 100, 10, 10, time.Minute, nil)
	for _, id := range []string{"", "ab", "abcd"} {
		if j := findJob(e.S, id); j != nil {
			t.Errorf("%q picked %s", id, j.ID)
		}
	}
	if j := findJob(e.S, "abcd1"); j == nil || j.ID != "abcd1111" {
		t.Fatal("unique prefix")
	}
	if j := findJob(e.S, "abcd2222"); j == nil {
		t.Fatal("exact id")
	}
}
