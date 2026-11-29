package runner

import (
	"fmt"
	"strings"

	"github.com/mcpware/ramroom/internal/msg"
	"github.com/mcpware/ramroom/internal/queue"
)

// WaitTable renders the running jobs a waiting job is shown, and what it can
// do about it (spec-ramd-go §16.13 item 3). "" when there is no table.
func WaitTable(t *queue.Table) string {
	if t == nil || len(t.Rows) == 0 {
		return ""
	}
	g := func(mb float64) string { return fmt.Sprintf("%.1fG", mb/1024) }
	var b strings.Builder
	b.WriteString(msg.T("行緊嘅 job（預多咗最多排先）：\n", "running jobs (most over-reserved first):\n"))
	b.WriteString(fmt.Sprintf("  %-10s %-20s %-24s %7s %7s %9s %-7s %7s\n", "id", msg.T("擁有者", "owner"), "label",
		msg.T("預留", "reserved"), msg.T("用緊", "using"), msg.T("10分鐘最高", "peak 10m"), msg.T("3分鐘", "3 min"),
		msg.T("預多咗", "over")))
	for _, r := range t.Rows {
		trend := msg.T("平穩", "flat")
		if r.Trend == "rising" {
			trend = msg.T("升緊", "rising")
		}
		b.WriteString(fmt.Sprintf("  %-10.10s %-20.20s %-24.24s %7s %7s %9s %-7s %7s\n", r.ID, r.Owner, r.Label,
			g(r.ReservedMB), g(r.CurMB), g(r.PeakMB), trend, g(r.OverMB)))
	}
	wait := msg.T("幾時有位未知", "start time not known")
	if t.ETA > 0 {
		wait = fmt.Sprintf(msg.T("預計 %s", "expected around %s"), clock(t.ETA))
	}
	b.WriteString(fmt.Sprintf(msg.T("你可以：調低預多咗嘅 job（`ramroom reserve <id> <大小> --why \"<原因>\"`）、縮細自己（--mem）、或者等（%s）。",
		"you can: lower an over-reserved job (`ramroom reserve <id> <size> --why \"<reason>\"`), make this job smaller (--mem), or wait (%s)."), wait))
	return b.String()
}
