# Similar tools

[← README](../README.md) · [廣東話](similar-tools.zh-HK.md)

## Choosing a tool in December 2026

These are documented features. The historical comparison below covers November versions. There is no head-to-head speed test here.

## Which tool fits my workload?

- [Ramroom](https://github.com/mcpware/ramroom) shares a queue across Claude Code and Codex, learns from earlier commands and offers idle session cleanup.
- [Claude Load](https://github.com/Gerrux/claude-load) shows CPU and RAM by Claude Code session and includes the runq scheduler.
- [Hibernaut](https://github.com/abdulhaseeb7603/hibernaut) focuses on sleeping and waking idle Claude Code sessions and checks for possible drafts.
- [Membrake](https://github.com/DivMode/membrake) queues heavy commands on macOS and adjusts reservations as measured use settles.
- [Robosled](https://github.com/robosled/robosled) (formerly coreslot) supports Linux, WSL2 and macOS and can restart jobs marked restartable.
- [Hostslot](https://github.com/ryusenkei-inc/hostslot) also schedules CPU slots and assigns a development server port to each worktree.
- [agent-queue](https://github.com/creatorofuniverses/agent-queue) offers CPU and memory budgets for Linux jobs.
- [agentop](https://github.com/thesatellite-ai/agentop) lets you review idle sessions and close them manually.
- [oomph](https://github.com/AVGVSTVS96/oomph) can pause fast-growing Linux processes.

## 2026-11-28


This problem got a lot of attention in late 2026, and several people built tools for it at the same time. I read the README and source of each one on 28 November 2026, and ran the ones that work on Linux in an isolated sandbox.

| | OS | waits for free RAM before starting | learns each command's memory | when RAM runs low | pauses runaways | closes idle AI sessions and reopens them | tells the agent |
|---|---|---|---|---|---|---|---|
| **ramroom** | Linux, macOS, Windows | yes | yes (p90 of last 20 peaks) | stops in an order you choose, then re-queues or restarts | yes (not Windows) | yes | pushed into the session that started the job |
| [hostslot](https://github.com/ryusenkei-inc/hostslot) | Linux, macOS, Windows | yes, plus CPU slots | yes (peak per repo + command) | stops the largest background job | no | no | through its hook when a command runs |
| [coreslot](https://github.com/core-slot/coreslot) | macOS (Linux experimental) | yes | yes (p90 of last 20 runs) | kills the newest commands, which queue again | no | no | through its hook and the command's output |
| [membrake](https://github.com/DivMode/membrake) | macOS | yes | yes (largest peak per command) | freezes, then kills | yes | no | a command you configure (`--on-event`) |
| [memguard](https://github.com/tsmartin29/memguard) | macOS | yes (you declare the size) | no | pauses, then stops the biggest session job | yes | no | macOS notification |
| [oomph](https://github.com/AVGVSTVS96/oomph) | Linux | no (warns via hook) | no | pauses the fastest-growing job | yes | no | on that agent's next command |
| [clearway](https://github.com/AW-HTK/clearway) | Windows, WSL | yes (you declare the size) | no | nothing | no | no | MCP tools |
| [agent-slots](https://github.com/staterijndael/agent-slots) | macOS, Linux | fewer slots while RAM is low | run time only | nothing | no | no | hooks |
| [oomguard](https://github.com/trentshaines/oomguard) | macOS | no | no | kills the biggest job | no | no | types into the owning agent's tmux pane |
| [agent-throttle](https://github.com/lucasrosati/agent-throttle) | macOS, Linux | extra slots only if RAM allows | one machine-wide p90, not per command | nothing (timeouts only) | no | no | hook messages |
| [earlyoom](https://github.com/rfjakob/earlyoom), [nohang](https://github.com/hakavlad/nohang), [systemd-oomd](https://www.freedesktop.org/software/systemd/man/latest/systemd-oomd.service.html) | Linux | no | no | kills the biggest process or cgroup | no | no | desktop notification (earlyoom, nohang) |
| [pueue](https://github.com/Nukesor/pueue) | Linux, macOS, Windows | no (fixed number of parallel tasks) | no | nothing | by hand | no | callback hook |

Closing idle sessions is not unique to ramroom any more. [Mac Memory Monitor](https://github.com/ryan-helou/MacMemoryMonitor) pauses idle Claude Code sessions on macOS and tells you `claude --continue` to get them back; Claude Code itself sheds its own background sessions (`claude agents`) under memory pressure, pinned ones last; [Orca](https://github.com/stablyai/orca) lets you put a whole worktree to sleep by hand and wake its agents later. What ramroom adds is doing it on Linux and macOS terminals too, in an order you set, together with the job queue.

Also worth knowing: [Claude-Fleet](https://github.com/mbelsis/Claude-Fleet) checks free memory before Claude starts a subagent; [Nomi](https://github.com/Cookieboty/nomi-ai) is an agent workbench with a memory guard that pauses the agents it started; [agent-jobq](https://github.com/AmirrezaYousefzadeh/agent-jobq) is a cgroup queue for a Linux server shared by people and agents, with EASY backfill. clearway, agent-jobq, membrake and coreslot all let small jobs jump the queue only when that doesn't delay the first one; ramroom took that rule from them.

If ramroom isn't what you need: hostslot also hands each worktree its own dev-server port, membrake has the most detailed macOS research of any of them, and earlyoom is the safe choice if you only want Linux to stop freezing.
