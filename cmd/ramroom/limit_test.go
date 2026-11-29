package main

import (
	"testing"

	"github.com/mcpware/ramroom/internal/config"
	"github.com/mcpware/ramroom/internal/msg"
	"github.com/mcpware/ramroom/internal/plat"
)

// spec-ramd-go §16.11: status says the container limit; the floor ratio uses it,
// with minimums of 256/128 MB and a never-seen job guessed at limit ÷ 4 (11-28 follow-up).
func TestLimitTextAndFloor(t *testing.T) {
	msg.SetLang("yue")
	if got := limitText(2048); got != "（container 上限 2.0 GB）" {
		t.Fatalf("got %q", got)
	}
	if limitText(0) != "" {
		t.Fatal("no limit must print nothing")
	}
	mi := plat.MemInfo{TotalMB: 30720, AvailMB: 1400, LimitMB: 2048}
	t.Setenv("RAMROOM_CONFIG", t.TempDir()+"/none.toml")
	c, err := config.LoadLimited(mi.FloorBaseMB(), mi.Limited())
	if err != nil {
		t.Fatal(err)
	}
	// 2048 × 4096/30720 = 273, 2048 × 2048/30720 = 136 (minimums 256/128); a 4 GB floor would never admit anything
	if c.FloorMB != 273 || c.HardMB != 136 || c.MaxNeedMB() != 2048-273 || c.UnknownNeedMB != 512 {
		t.Fatalf("floor %v hard %v maxneed %v unknown %v", c.FloorMB, c.HardMB, c.MaxNeedMB(), c.UnknownNeedMB)
	}
	// a 1 GB job now fits a 2 GB container with 1.4 GB free: 1400 − 1024 ≥ 273
	if mi.AvailMB-1024 < c.FloorMB {
		t.Fatal("a 1 GB job must be able to start in a 2 GB container")
	}
	// a tiny container: the minimums hold
	small := plat.MemInfo{TotalMB: 30720, LimitMB: 512}
	c, _ = config.LoadLimited(small.FloorBaseMB(), small.Limited())
	if c.FloorMB != 256 || c.HardMB != 128 || c.UnknownNeedMB != 128 {
		t.Fatalf("512 MB limit: floor %v hard %v unknown %v", c.FloorMB, c.HardMB, c.UnknownNeedMB)
	}
	// no limit: the machine's defaults, unchanged
	none := plat.MemInfo{TotalMB: 30720}
	c, _ = config.LoadLimited(none.FloorBaseMB(), none.Limited())
	if c.FloorMB != 4096 || c.HardMB != 2048 || c.UnknownNeedMB != 1024 {
		t.Fatalf("no limit: floor %v hard %v unknown %v", c.FloorMB, c.HardMB, c.UnknownNeedMB)
	}
}
