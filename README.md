<div align="center">

# ramroom

### Run ten Claude Code and Codex sessions on one laptop without it freezing.

Heavy commands wait until there's enough free memory, then run.

<a href="https://github.com/mcpware/ramroom/releases"><img alt="release" src="https://img.shields.io/github/v/release/mcpware/ramroom?style=flat-square"></a> <img alt="Linux, macOS, Windows" src="https://img.shields.io/badge/platform-Linux%20%7C%20macOS%20%7C%20Windows-blue?style=flat-square"> <img alt="one Go binary" src="https://img.shields.io/badge/one%20Go%20binary-no%20dependencies-00ADD8?style=flat-square"> <a href="LICENSE"><img alt="MIT" src="https://img.shields.io/badge/license-MIT-green?style=flat-square"></a>

**[Install](#install) · [How it works](docs/how-it-works.md) · [vs. similar tools](docs/similar-tools.md) · [Where the design comes from](docs/design-sources.md) · [廣東話](README.zh-HK.md)**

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

## Why I made this

A few agents are working at once, each running its own script. One of them starts a big one. It has no idea what the others are about to run, and they have no idea about it. Between them they eat all the RAM.

On my Ubuntu laptop that means the whole machine freezes. Mouse, keyboard, everything just stops. Then you either restart and lose whatever was open, or you sit there and hope the memory frees up by itself.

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
backtest     7 GB  runs
build        4 GB  waits: "your turn ~06:31"
old browser  3 GB  closed first if RAM runs short
→ never drops under the floor you set*
```

</td></tr>
</table>

<sub>* As far as it can: a single job that grows faster than anything can be freed still loses to the kernel. That happened once in 12 days (see the numbers below).</sub>

## What it does

<p align="center"><img src="docs/img/funnel.jpg" alt="Robots toss 3, 7, 4 and 1 GB boxes into a glass funnel above a laptop. The boxes queue at the neck as the usher turns a valve to release one at a time. The RAM bar stays below the dashed line." width="720"></p>

- **Heavy commands queue.** An agent runs a heavy command as `ramroom run -- <cmd>`. If there's room it starts right away and acts exactly like the plain command. If not, it waits, and the agent gets a rough time for when it can start.
- **It learns real sizes.** ramroom remembers how much memory each command used last time. So the next run reserves the real number, even if the AI guessed too low.
- **Cheapest things close first.** If memory still gets tight, it closes things in the order you picked. By default that's browsers an AI forgot about, then Claude sessions nobody has touched for an hour, then jobs that can pick up where they stopped, and everything else last.
- **The agent hears about it.** When a background job finishes, gets queued or gets killed, the session that started it gets a notice, so Claude can handle it while you're away.
- **Runaways get flagged.** If a job keeps growing every minute and would fill the machine within ten, ramroom flags it. You can let it pause the job too.
- **Small commands never wait.** `ls`, `git status` or a quick script run straight through. Only the heavy ones go through the queue.

Two defaults you should know about: ramroom may close a Claude session idle for over an hour (history stays, `ramroom resume <name>` brings it back), and browsers an AI is driving. Browsers you opened yourself are never touched. Setup asks about both.

<table>
<tr><td align="center" width="50%"><img src="docs/img/queue.jpg" alt="A robot with a 7 GB box waits with a ticket saying your turn ~06:31 while a small box goes straight in"><br><sub>Heavy jobs wait for room; small ones go straight in</sub></td><td align="center" width="50%"><img src="docs/img/order.jpg" alt="Five steps: browser, idle, resumable, checkpoint, the rest, with an arrow saying closed first"><br><sub>When RAM runs short, things close in your order</sub></td></tr>
<tr><td align="center" width="50%"><img src="docs/img/sleep.jpg" alt="An idle robot is put in a cloakroom locker and later comes out remembering everything"><br><sub>Idle sessions sleep and come back with their history</sub></td><td align="center" width="50%"><img src="docs/img/notice.jpg" alt="A pigeon carries a done note from a finished job to a robot at a desk at night"><br><sub>The session that started a job hears how it went</sub></td></tr>
<tr><td align="center" colspan="2"><img src="docs/img/runaway.jpg" alt="The usher watches a balloon-like job grow every minute, hand over a pause button" width="400"><br><sub>A job that keeps growing gets flagged, or paused</sub></td></tr>
</table>

## See it run

![A training job waits while another session's 7 GB backtest runs, is told when its turn comes, then starts by itself](docs/demo.gif)

<sub>Simulated demo: free RAM is pinned at 13 GB by a test setting so the queue looks the same every time. The commands, messages and waiting are real ramroom.</sub>

What the agent sees when there isn't room yet:

```
$ ramroom run --mem 6G -- python3 train.py
ramroom: queued (#1) train.py: not enough RAM: 13000 MB free − 4658 MB reserved by running jobs, not used yet (shared buffer) − this job 6144 MB = 2198 MB, must keep ≥4096 MB; expected around 16:17 (when backtest ends); with 4.1 GB or less it would start now (--mem 4.1G)
ramroom: waited 10 s, starting now: train.py
```

## Day to day

```
ramroom run --mem 3G -- python3 train.py   # queue a heavy command
ramroom status                             # what's running, what's waiting, how much is free
ramroom resume --all                       # reopen sessions ramroom closed
```

Everything else (all commands, the stop order, how "about to run out" is measured on each OS, known limits) is in [How it works](docs/how-it-works.md).

## Real numbers from my own laptop

<table>
<tr>
<td align="center" width="25%"><b>25,868</b><br>agent jobs run through it<br><sub>12 days, one laptop</sub></td>
<td align="center" width="25%"><b>2,218</b><br>jobs waited their turn<br><sub>median wait 56 s</sub></td>
<td align="center" width="25%"><b>44</b><br>idle sessions put to sleep<br><sub>to make room, resumable</sub></td>
<td align="center" width="25%"><b>0</b><br>reboots<br><sub>3 close calls</sub></td>
</tr>
</table>

From the Python version of ramroom (then called ramd) on my own laptop (30 GB RAM, Linux), 16 to 27 November 2026, with many Claude Code and Codex sessions running data jobs side by side:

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
| times the whole machine ran out of memory and the kernel had to kill something | 15, on 4 different days (9 of them in one night, 5 Nov) | 3, all on the night of 23 Nov. None in the 6 days since. (One more on 16 Nov happened that morning, before ramroom first started.) |
| hard resets (held the power button, no clean shutdown) | 1, the same night as those 9 kills | 0. The laptop has stayed up since 8 November |

Two caveats. A full freeze doesn't always leave a log line, because the machine can lock up before the kernel's OOM killer acts, so the first row is a floor. And I didn't run identical work in both halves, so this is not a controlled test. The counts come from `/var/log/kern.log*` and `last -x`, through `analysis/前後對比.py` in the machine-coordination repo.

## FAQ

### How do I stop parallel Claude Code sessions from crashing my machine?

Install the plugin and let Claude run heavy commands through `ramroom run`. Jobs then wait for room instead of piling up, and if memory still runs low ramroom frees it in the order you picked before the kernel steps in.

### Does ramroom limit how much memory a job can use?

No. `--mem` only decides when a job may start. A job can use more than it said; ramroom notices, learns the new peak for next time, and if the machine gets into danger the job takes its place in the stop order.

### Will it kill my browser or editor?

Not the ones you opened. Out of the box, the only things outside ramroom's own jobs that it may close are browsers an AI is driving (recognised by their automation flags) and idle Claude Code sessions, which can be reopened. Anything else only if you register it.

### What happens to a job ramroom stops?

It gets SIGTERM (Ctrl+Break on Windows) and 60 seconds to save. With `--checkpoint --restart` it queues again and continues on its own when there is room. Without them the notice tells you the `--mem` to use when you run it again.

### Does it work with Codex or other agents?

Yes for queueing and stopping; any command can go through `ramroom run`. Closing and reopening idle sessions and pushed notices are Claude Code only for now.

## Status

0.1.0, first public release, tested end to end on Linux (with and without systemd), macOS and Windows. Expect rough edges and please [open an issue](https://github.com/mcpware/ramroom/issues) when you hit one.

By the authors of [PokeClaw](https://github.com/agents-io/PokeClaw) (1,180★) and [Cross-Code Organizer](https://github.com/mcpware/cross-code-organizer) (395★).

Illustrations made with Google Gemini.

## License

MIT
