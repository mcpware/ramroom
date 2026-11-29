package main

import (
	"slices"
	"testing"

	"github.com/mcpware/ramroom/internal/config"
	"github.com/mcpware/ramroom/internal/testkit"
)

func TestEmergencyOrder(t *testing.T) {
	c := testkit.New(t).C
	c.StopFirst = []config.StopFirst{{Name: "Browser"}, {Name: "Editor"}}
	c.RunawayAction = "act"
	c.ReapIdleClaudeSessions = true
	want := []string{"失控工作", "Browser", "Editor", "可以收停嘅閒置對話", "有存進度嘅工作", "其餘工作同可以停嘅系統單元"}
	if got := emergencyOrder(c); !slices.Equal(got, want) {
		t.Fatal(got)
	}
	c.RunawayAction = "notify"
	c.ReapIdleClaudeSessions = false
	c.StopFirst = nil
	if got := emergencyOrder(c); !slices.Equal(got, want[4:]) {
		t.Fatal(got)
	}
}
