<div align="center">

# Ramroom

**README · 10 languages**

**English** · [廣東話](README.zh-HK.md) · [简体中文](README.zh-Hans.md) · [日本語](README.ja.md) · [한국어](README.ko.md) · [Deutsch](README.de.md) · [Español](README.es.md) · [Français](README.fr.md) · [Português](README.pt.md) · [Русский](README.ru.md)

### A shared RAM queue for Claude Code and Codex

Claude Code and Codex each see 10 GB free. Each starts a 6 GB analysis. That can freeze your laptop.

Ramroom reserves memory when the first job starts. The second waits for room. Smaller jobs can still run if they fit.

[Why I built it](https://dev.to/ithiria894/ever-had-your-ai-agents-freeze-your-computer-3j8e) · [Try the queue tests](docs/queue-checks.md)

<a href="https://github.com/mcpware/ramroom/releases"><img alt="release" src="https://img.shields.io/github/v/release/mcpware/ramroom?style=flat-square"></a> <img alt="Linux, macOS, Windows" src="https://img.shields.io/badge/platform-Linux%20%7C%20macOS%20%7C%20Windows-blue?style=flat-square"> <img alt="one Go binary" src="https://img.shields.io/badge/one%20Go%20binary-no%20dependencies-00ADD8?style=flat-square"> <a href="LICENSE"><img alt="MIT" src="https://img.shields.io/badge/license-MIT-green?style=flat-square"></a>

**[Install](#install) · [Git worktrees](#do-i-need-to-set-up-ramroom-in-every-git-worktree) · [How it works](docs/how-it-works.md) · [vs. similar tools](docs/similar-tools.md) · [Where the design comes from](docs/design-sources.md) · [廣東話](README.zh-HK.md)**

[English · Ramroom ↗](https://mcpware.github.io/ramroom/)

</div>

<p align="center"><img src="docs/img/cover.jpg" alt="A bow-tied usher lets a 1 GB box into a laptop-shaped elevator marked MAX 16 GB. The 6 GB and 4 GB boxes are inside, and the robot with 12 GB gets a next ride ticket." width="800"></p>

## Install

In Claude Code:

```
/plugin marketplace add mcpware/ramroom
/plugin install ramroom@mcpware
```

Then tell Claude **"set up ramroom"**. It looks through your last three weeks of sessions, then asks you six short questions. Each one has a default taken from your own session history.

<details>
<summary>No plugin, Codex, or a plain terminal</summary>

Grab a binary from [Releases](https://github.com/mcpware/ramroom/releases), or:

```
go install github.com/mcpware/ramroom/cmd/ramroom@latest
ramroom setup --defaults
```

Codex and plain terminals queue and stop jobs the same way. They don't get notices pushed into the session; `ramroom status` lists the last 24 hours of them. `ramroom setup` prints the hook to add to `~/.codex/hooks.json`.
</details>

Install with Homebrew on macOS or Linux

```sh
brew tap mcpware/ramroom https://github.com/mcpware/ramroom
brew install mcpware/ramroom/ramroom
ramroom setup
```

## Why I made this

I use my Ubuntu laptop as a server. Most days I connect remotely, so I rarely see the Chrome windows my agents leave open or the old sessions still running.

Then Claude Code and Codex would kick off big Python jobs at the same time. Even the mouse and keyboard would stop responding. I wanted each agent to know how much RAM the others were about to use without having to sit there and watch them.

<p align="center"><img src="docs/img/problem.jpg" alt="Robots each thinking plenty of room shove boxes into a laptop; the RAM bar cracks and the screen says FROZEN" width="640"></p>

<table>
<tr><th width="50%">Without ramroom</th><th width="50%">With ramroom</th></tr>
<tr><td>

<img src="docs/img/without.jpg" alt="Four robots push 3, 7, 4 and 3 GB boxes into a laptop at once. The RAM bar turns red, the screen reads FROZEN and the cursor is iced over." width="100%">

```
test suite   3 GB  ┐
backtest     7 GB  ├ start together
build        4 GB  │
old browser  3 GB  ┘
17 GB on a 16 GB laptop
→ the whole machine freezes
```

</td><td>

<img src="docs/img/with.jpg" alt="The usher closes an old browser window first. A 3 GB box goes in while the robot with 7 GB holds a ticket reading your turn ~06:31. The teal RAM bar stays below the dashed line." width="100%">

```
test suite   3 GB  runs
backtest     7 GB  waits: "your turn ~06:31"
build        4 GB  runs
old browser  3 GB  closed first if RAM runs short
→ leaves room for the next task when it can*
```

</td></tr>
</table>

<sub>* As far as it can: a single job that grows faster than anything can be freed still loses to the kernel. That happened once in 12 days (see the numbers below).</sub>

## What it does

<p align="center"><img src="docs/img/funnel.jpg" alt="Robots toss 3, 7, 4 and 1 GB boxes into a glass funnel above a laptop. The boxes queue at the neck as the usher turns a valve to release one at a time. The RAM bar stays below the dashed line." width="720"></p>

- **Heavy commands queue.** An agent runs a heavy command as `ramroom run -- <cmd>`. If there's room it starts right away and acts exactly like the plain command. If not, it waits, and the agent gets a rough time for when it can start.
- **It learns from earlier runs.** Ramroom uses recent memory peaks and command arguments to estimate how much to reserve.
- **Cheapest things close first.** If memory still gets tight, it closes things in the order you picked. By default that's browsers an AI forgot about, then Claude sessions nobody has touched for an hour, then jobs that can pick up where they stopped, and everything else last.
- **The agent hears about it.** When a background job finishes, gets queued or gets killed, the session that started it gets a notice, so Claude can handle it while you're away.
- **See the queue.** Run `ramroom board` to see running, waiting and finished jobs. See [recovery settings](docs/0.2.md) to configure additional safeguards.
- **Small commands have a fast lane.** Known small jobs can skip the queue when there is enough room to run safely.

**Choose what Ramroom can close during setup.** When memory runs low, it can close browsers controlled by agents. On Linux and macOS, eligible Claude Code sessions can also close after 65 minutes of inactivity by default. This is off by default on Windows. Use `ramroom resume <name>` to reopen a saved conversation. Unsent drafts may be lost.

<table>
<tr><td align="center" width="50%"><img src="docs/img/queue.jpg" alt="A robot with a 7 GB box waits with a ticket saying your turn ~06:31 while a small box goes straight in"><br><sub>Heavy jobs wait for room; small ones go straight in</sub></td><td align="center" width="50%"><img src="docs/img/order.jpg" alt="Five steps: browser, idle, resumable, checkpoint, the rest, with an arrow saying closed first"><br><sub>When RAM runs short, things close in your order</sub></td></tr>
<tr><td align="center" width="50%"><img src="docs/img/sleep.jpg" alt="An idle robot is put in a cloakroom locker and later comes out remembering everything"><br><sub>Idle sessions sleep and come back with their history</sub></td><td align="center" width="50%"><img src="docs/img/notice.jpg" alt="A pigeon carries a done note from a finished job to a robot at a desk at night"><br><sub>The session that started a job hears how it went</sub></td></tr>
<tr><td align="center" colspan="2"><img src="docs/img/runaway.jpg" alt="The usher watches a balloon-like job grow every minute, hand over a pause button" width="400"><br><sub>A job that keeps growing gets flagged, or paused</sub></td></tr>
</table>

### Do I need to set up Ramroom in every Git worktree?

No. On the same machine, all worktrees under your user account share one queue by default. Five agents can work in five different directories at once if there’s enough RAM. Each job runs in the directory where you started it.

For example, run your tests in one worktree and an analysis in another. Replace these example commands with your own.

```sh
# Terminal in worktree A
ramroom run -- python3 -m unittest

# Terminal in worktree B
ramroom run -- python3 analysis.py
```

Run `ramroom board` from either directory to see both jobs. Setting `RAMROOM_STATE_DIR` to different directories creates separate queues.

## Day to day

What the agent sees when there isn't room yet:

```
$ ramroom run --mem 6G -- python3 train.py
ramroom: queued (#1) train.py: not enough RAM: 13000 MB free − 4658 MB reserved by running jobs, not used yet (shared buffer) − this job 6144 MB = 2198 MB, must keep ≥4096 MB; expected around 16:17 (when backtest ends); with 4.1 GB or less it would start now (--mem 4.1G)
ramroom: waited 10 s, starting now: train.py
```

```
ramroom run --mem 3G -- python3 train.py   # queue a heavy command
ramroom status                             # what's running, what's waiting, how much is free
ramroom resume --all                       # reopen sessions ramroom closed
```

Everything else (all commands, the stop order, how "about to run out" is measured on each OS, known limits) is in [How it works](docs/how-it-works.md).

## Real numbers from my own laptop

These 12 days cover the earlier Python version (ramd) on Linux.

<table>
<tr>
<td align="center" width="25%"><b>25,868</b><br>agent jobs run through it<br><sub>12 days, one laptop</sub></td>
<td align="center" width="25%"><b>2,218</b><br>jobs waited their turn<br><sub>median wait 56 s</sub></td>
<td align="center" width="25%"><b>44</b><br>idle sessions put to sleep<br><sub>to make room, resumable</sub></td>
<td align="center" width="25%"><b>0</b><br>reboots<br><sub>3 close calls</sub></td>
</tr>
</table>

From 16 to 27 November 2026, Claude Code and Codex ran data jobs side by side on my 30 GB laptop.

| | |
|---|---|
| jobs run through ramroom | 25,868, started by 378 different owners, nearly all Claude Code and Codex sessions |
| jobs that peaked over 1 GB / over 4 GB | 2,426 / 451 (largest 15.9 GB) |
| jobs that had to wait | 2,218 (median wait 56 s) |
| times free RAM fell under 2 GB | 3 episodes. Twice ramroom made room in time and the kernel killed nothing. On 23 November one job grew to 19 GB faster than ramroom could free memory, and the kernel killed it and 2 other processes. The laptop never needed a reboot |
| idle Claude sessions closed to make room | 44; 12 sessions reopened with `ramroom resume` |

The script that produces these numbers from ramroom's own log is in the machine-coordination repo (`analysis/實戰統計.py`). Test runs are counted separately and left out.

### Before and after

ramroom (then called ramd) went live on my laptop on 16 November. The kernel log goes back to 1 November, so here are the two weeks before next to the two weeks after:

| | 1–15 Nov, without it | 16–29 Nov, with it |
|---|---|---|
| processes killed when the whole laptop ran out of RAM | 15 across 5 incidents | 3 in one incident after startup. One additional process died before startup on 16 Nov. |
| forced resets recorded in these periods | 1 | 0 |

Two caveats. A full freeze doesn't always leave a log line, because the machine can lock up before the kernel's OOM killer acts, so the first row is a floor. And I didn't run identical work in both halves, so this is not a controlled test. The counts come from `/var/log/kern.log*` and `last -x`, through `analysis/前後對比.py` in the machine-coordination repo.

## FAQ

### Does queuing slow down parallel jobs?

On 28 November 2026 we tested an earlier build (`0ebfb76`) with four data jobs sharing a 6 GiB limit on Linux. In ten paired tests the queue spent less time under memory pressure in eight pairs and finished faster on average in four. Neither group had an out-of-memory kill. See the [benchmark chart and limitations](https://mcpware.github.io/ramroom/benchmark/) and [raw measurements](evidence/).

### Why does my laptop freeze if each AI agent checks free RAM?

Two agents can each see 10 GiB free before either starts a 6 GiB analysis. Ramroom counts a new job as soon as it gets a place. The next agent sees how much memory has already been promised. [Reproduce the three-job test](docs/queue-checks.md).

### What if an agent overestimates how much RAM a job needs?

Ramroom learns from past runs. If a job requests 8 GiB and stays at 2 GiB for two minutes, the queue can count 3 GiB. Run `ramroom board` to see the extra memory held for running jobs.

### Does every command on my computer join the queue?

Commands submitted through `ramroom run` join the queue. With the hook installed, you can enable `auto_queue` for commands known to use substantial memory. It is off by default. Other programs can still start outside the queue.

### How do I stop parallel Claude Code sessions from crashing my machine?

Install the plugin and let Claude run heavy commands through `ramroom run`. Jobs then wait for room instead of piling up, and if memory still runs low ramroom frees it in the order you picked before the kernel steps in.

### Does ramroom limit how much memory a job can use?

No. `--mem` only decides when a job may start. A job can use more than it said; ramroom notices, learns the new peak for next time, and if the machine gets into danger the job takes its place in the stop order.

### Will it kill my browser or editor?

Not the ones you opened. Out of the box, the only things outside ramroom's own jobs that it may close are browsers an AI is driving (recognised by their automation flags) and idle Claude Code sessions, which can be reopened. Anything else only if you register it.

### What happens to a job ramroom stops?

It gets SIGTERM (Ctrl+Break on Windows) and 60 seconds to save. With `--checkpoint --restart` it queues again and continues on its own when there is room. Without them the notice tells you the `--mem` to use when you run it again.

### Does it work with Codex or other agents?

Any command can queue. Linux users can opt into [idle Codex recovery](docs/0.2.md) for local terminals in detached tmux. Direct notifications still require Claude Code.

## Status

[Version 0.3.0](https://github.com/mcpware/ramroom/releases/latest) passed the Go unit suite and targeted race checks on Linux. The macOS and Windows binaries were cross-compiled. Native runtime testing on those platforms is still pending.

By the authors of [PokeClaw](https://github.com/agents-io/PokeClaw) and [Cross-Code Organizer](https://github.com/mcpware/cross-code-organizer).

Illustrations made with Google Gemini.

## License

MIT
