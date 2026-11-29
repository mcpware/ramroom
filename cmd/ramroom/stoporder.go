package main

import (
	"github.com/mcpware/ramroom/internal/config"
	"github.com/mcpware/ramroom/internal/logx"
	"github.com/mcpware/ramroom/internal/msg"
)

// emergencyOrder describes the configured tiers in daemon.Step (§4, §16.9).
func emergencyOrder(c *config.Config) []string {
	var order []string
	act := c.RunawayAction == "act"
	if act {
		order = append(order, msg.T("失控工作", "Runaway jobs"))
	}
	for _, program := range c.StopFirst {
		order = append(order, program.Name)
	}
	if c.ReapIdleClaudeSessions {
		order = append(order, msg.T("可以收停嘅閒置對話", "Eligible idle sessions"))
	}
	order = append(order, msg.T("有存進度嘅工作", "Checkpointed jobs"), msg.T("其餘工作同可以停嘅系統單元", "Remaining jobs and eligible units"))
	logx.Event("status_stop_order", logx.F{"runaway_act": act, "programs": len(c.StopFirst), "idle_sessions": c.ReapIdleClaudeSessions, "entries": len(order)})
	return order
}
