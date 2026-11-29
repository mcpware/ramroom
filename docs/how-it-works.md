# How ramroom works

[← README](../README.md) · [廣東話](how-it-works.zh-HK.md)

## Turned on by default, and you are asked first

Two things ramroom does out of the box surprise people, so here they are up front:

1. When memory runs low, ramroom may close a Claude Code session that nobody has talked to for over an hour and that has nothing running. Its conversation stays on disk. `ramroom resume <name>` reopens it in the same folder with the same history. A closed idle session gives back a few hundred MB each (median 337 MB on my machine).
2. When RAM is short it closes browsers an AI is driving (the ones it forgot to close) before anything else. Browsers you opened yourself are never touched: ramroom only matches browsers started with an automation flag. Nothing else outside ramroom is touched unless you register it.

The first time ramroom runs, it refuses to start jobs until it has been set up, and the Claude Code plugin has Claude ask you six questions (what may be stopped first, whether to close idle sessions, autostart, which folders count as everyday work, what to do with runaway jobs, and whether to queue heavy commands by themselves when the AI forgets). Every answer has a stated default. On Windows, closing idle sessions stays off until it has been tested there.

## What it does

- Queues heavy commands. `ramroom run -- <cmd>` waits until there is room, then runs the command as if ramroom were not there: same output, exit code, folder and environment.
- Learns what each job needs. ramroom keeps the peak memory of the last 20 runs of each kind of job, and of each exact command, and reserves the 90th percentile of that exact command. The same script with arguments it has never seen reserves the highest peak that kind of job ever reached, and does not use the fast lane. `--mem 3G` gives a starting guess; it is used for queueing only and is never a limit. When both exist, the larger one wins, so neither the AI nor the history can under-reserve alone. A command seen for the first time borrows from similar ones: the median peak of commands that start with the same two words (`go test ./x` from other `go test` runs), else the same first word; interpreters (`python3 x.py`, `python -m mod`) don't borrow, because the interpreter says nothing about the job. With nothing similar it reserves 1 GB. A second copy of a brand-new command waits until the first has been measured (at most 2 minutes), so two unknown 30 GB jobs can't both start on a 1 GB guess.
- Tells the AI when its turn comes. A waiting job's message says when the first job in line should start ("expected around 06:31, after go test finishes") and, if a smaller size would start now, how small ("at 0.9 GB or less it starts now: --mem 0.9G").
- Orders the queue: jobs you moved to the front (`ramroom bump`), then jobs an AI marked urgent with a reason (`--urgent WHY`, one per session at a time, 10 a day; the sessions it overtook are told), then restarts, then jobs a person started, then everyday work in folders you listed, then the rest, first come first served. A job behind the first one may start early only if that does not delay the first one's expected start, and once the first one has waited 20 minutes nobody jumps it. A job that could not start even if every ramroom job ended (other programs hold the memory) does not hold up the queue: it is told what size would fit, and the next job that can fit is protected in its place. Tiny jobs (256 MB or less, size known) never queue.
- Keeps one shared buffer instead of holding every job's unused reservation. A new job starts when free memory, minus the largest unused reservation of any single running job, minus the new job, still leaves the floor (several jobs rarely all grow to their peak at once, but the biggest one must fit). Jobs with `--checkpoint --restart` don't count. A job that only got in this way (adding up every job's unused reservation would have kept it waiting) is marked pooled, is told so when it starts, and is the first stopped within its group if memory runs short, newest first.
- Shows the AI the numbers when a job has to wait. The wait message carries a small table of running jobs (owner, reserved, using, highest in 10 minutes, flat or rising over 3 minutes, over-reserved), most over-reserved first, at most 5 rows; it comes with the first wait and again only when the numbers change by 0.5 GB or a job ends, at most once a minute. The AI can then lower a flat, over-reserved job of another session with `ramroom reserve <id> <size> --why "<reason>"` (the reason is required, it can never raise another session's job or go below what the job uses now, and the owner is told why), shrink its own `--mem`, or wait.
- Gives back what a job reserved but does not use. After a job has run for 10 minutes, its reservation shrinks to 1.5 × its highest use in the last 10 minutes (never below 512 MB). A job that reserved 6 GB but peaked at 2 GB drops to 3 GB, and the 3 GB goes to whoever is waiting. If the job later uses more, ramroom counts what it actually uses. This follows Borg (see "Where the design comes from"); the 10 minutes, 1.5× and 512 MB are judgment calls, not yet tuned on real data.
- Counts the whole process tree. A job that starts 10 workers is measured as 10 workers (cgroups on Linux, process groups on macOS, Job Objects on Windows).
- Stops things in your order before the machine runs out, once per second if needed:
  1. programs that can go any time. By default: browsers an AI is driving. AIs open a browser to do things for you and often forget to close it; one left open can hold several GB (on my laptop, one had been open for 24 hours holding 3.6 GB). ramroom recognises them by their automation flags (`--remote-debugging-port`, `--remote-debugging-pipe`, `--enable-automation`), so a browser you opened yourself is never touched, and an AI that needs one just opens it again. You can add other programs you know are safe to stop,
  2. Claude sessions idle for over an hour,
  3. jobs started with `--checkpoint --restart` (they save, queue again and continue on their own),
  4. jobs with `--checkpoint`,
  5. everything else started through ramroom, the one furthest over its reservation first.

  Within 3, 4 and 5, pooled jobs (above) go first, newest first.
- Restarts jobs the kernel killed, if you asked it to. With `--restart` a job that got OOM-killed goes back to the front of the queue with a bigger reservation (up to 3 times).
- Wakes the session that owns a job when something happens to it. With the Claude Code plugin, every change to a background job (`--detach`) goes straight into the Claude session that started it: queued, started, finished (exit code, time, peak RAM, log path), stopped by ramroom (and whether it queued itself again), killed by the system for lack of memory (with the `--mem` to use next time), runaway, paused. Claude wakes up on the notice and deals with it, so a job that fails while you are away is not left sitting there.
- Watches for jobs that go haywire. Every second it checks each job's memory. A job counts as runaway when all three hold: it grew every minute for 3 minutes without levelling off, by at least 1 GB in total, and at its current rate it would fill the machine's free memory within 10 minutes. Speed alone is not enough: in 26,640 normal jobs from my laptop (counted 27 November 2026), jobs that used over 1 GB grew at a median 1.1 GB a minute (peak divided by run time; the log has no per-second data). The 3 minutes, 1 GB and 10 minutes are judgment calls informed by how other tools do it, not yet tested on a real runaway case. By default ramroom only logs these, so you can see what it would catch. Switch it to act and it tells the owning session (how big, how fast, how long until memory runs out), pauses the job once memory gets short (nothing is lost; `ramroom thaw` continues it, `ramroom stop` ends it), and stops it first if the machine is in danger. If the system has killed programs for lack of memory before, setup suggests act.
- Fits itself to how you work. At setup, `ramroom survey` reads your recent Claude Code and Codex sessions (how many you run at once, how long you leave one before coming back, which commands ran long or got killed) and the system's out-of-memory log, so the suggested settings come from your own history, not one default for everyone.
- Keeps the AI aware of the machine. The plugin's hook is silent while memory is fine; when it is tight it adds one line before each shell command ("memory is tight: 2.9 GB free, 2 jobs waiting; run heavy commands with `ramroom run`, open fewer workers and browsers"), and when the machine is about to run out it refuses new subagents until a job finishes. Optional, off by default: `auto_queue` puts a command into the queue by itself if that kind of command used 1 GB or more before, for when the AI forgets `ramroom run`. Everyday commands are never touched.
- Predicts before you commit. `ramroom estimate --sizes 1,3,10 --full 100 -- python3 job.py --limit {n}` runs the job on small inputs and extrapolates the RAM for the full one, and says so when growth is not linear.

## Install

### As a Claude Code plugin (recommended)

```
/plugin marketplace add mcpware/ramroom
/plugin install ramroom@mcpware
```

The plugin ships a small launcher that downloads the right binary from GitHub Releases on first use and checks its SHA-256. It also adds a skill (so Claude knows when to use `ramroom run` and how to answer a notice) and a monitor (so background job notices reach the session). It also adds one PreToolUse hook (`ramroom hint`), silent while memory is fine: when free RAM is below the floor it adds one line before each shell command telling the AI memory is tight (`hint = "off"` turns it off), and when the machine is about to run out it refuses new subagents. It never blocks a shell command. Only if you turn on `auto_queue` (off by default; `ramroom setup` asks) does it rewrite a command, and only one whose kind used 1 GB or more before, into `ramroom run`, telling the AI it did so. Codex can use the same hook; `ramroom setup` prints what to add to `~/.codex/hooks.json` and never edits it itself.

Then ask Claude to "set up ramroom", or just start a heavy job. Before asking you anything, it runs `ramroom survey`: about a minute reading your own last 3 weeks of Claude Code and Codex sessions and the system's out-of-memory log. Then it walks you through the six questions with suggestions from your own numbers, for example "you usually come back to a session within 90 minutes, so close idle ones after 90, not 65".

### Without the plugin

Download a binary from [Releases](https://github.com/mcpware/ramroom/releases), or:

```
go install github.com/mcpware/ramroom/cmd/ramroom@latest
ramroom setup --defaults
```

Codex and plain terminals work the same way. They don't get pushed notices; `ramroom status` lists the last 24 hours of them.

## Commands

```
ramroom run [--mem 3G] [--label NAME] [--checkpoint] [--restart] [--max-wait SEC] [--detach] [--urgent WHY] -- <cmd...>
ramroom status [--json] [--top]      machine, jobs, queue, sessions, recent stops
ramroom stop <job-id>                ask a job to stop
ramroom thaw <job-id>                unfreeze a job ramroom paused
ramroom bump <job-id>                move a waiting job to the front (unbump puts it back)
ramroom reserve <job-id> <size> [--why WHY]  set a running job's reservation by hand (an AI lowering another session's job must say why)
ramroom sessions                     Claude sessions and whether they may be closed
ramroom reap <name> [--force]        close one idle Claude session now
ramroom resume <name>|--all          reopen closed Claude sessions
ramroom estimate --sizes 1,3,10 --full 100 -- <cmd with {n}>
ramroom setup [--defaults | flags]   write the config file
ramroom survey                       suggest settings from your own recent sessions
ramroom hint                         the plugin's hook (reads the hook's JSON on stdin)
ramroom daemon [--dry-run|--shadow]  the watcher (started automatically when needed)
```

A small daemon checks memory every second. You don't need to start it: the first `ramroom` command starts one if none is running. Settings live in `config.toml` (`ramroom status --json` prints the path). Messages are in English; `language = "yue"` switches them to Cantonese.

## How "about to run out" is decided

ramroom calls it danger when free memory is under a hard floor, or under a soft floor while the system is already struggling, two checks in a row. The floors default to about 13% and 7% of RAM (4 GB and 2 GB on a 30 GB machine) and can be changed.

| | free memory | "struggling" signal | threshold |
|---|---|---|---|
| Linux | `MemAvailable` | PSI memory `some avg10` | 10 |
| macOS | free + speculative + purgeable + file-backed pages | compressor fullness | 60% |
| Windows | `ullAvailPhys` | commit charge / commit limit | 90% |

The macOS and Windows thresholds are judgment calls, checked against normal readings on one machine each. If your machine disagrees, please open an issue with `ramroom status --json`.

## Known limits

- It is cooperative unless you turn on `auto_queue`. Commands not started with `ramroom run` don't queue. ramroom only stops one of them if a Claude or Codex session started it and it looks like a runaway (with runaway handling set to act), or if you registered it.
- macOS: ramroom runs as you and only manages your own processes. The macOS kernel does not kill runaway terminal commands, so ramroom is the only thing standing between them and a frozen Mac.
- Windows: no pausing of runaway jobs; background (`--detach`) jobs can't be asked to stop gently, only ended; memory is measured as commit, which reads higher than what is really in RAM; closing idle sessions is off by default until it has been tested on Windows. The Codex hook that `ramroom setup` prints has not been tried with Codex on Windows.
- macOS and Linux without systemd sample once a second, so a spike shorter than that can be missed, and processes that leave their process group (daemonize) are not counted.
- Notices depend on Claude Code's plugin monitors, which Claude Code marks experimental. Session names are read from `~/.claude/sessions/`, which is not a documented format.
- On Linux it reads the memory limit of the cgroup it runs in (Docker, devcontainer, systemd scope, CI) and counts only the room left under it; the default floor is then taken from that limit (at least 256 MB, and 128 MB for the hard line, instead of 1 GB and 512 MB), and a command never seen is guessed at a quarter of the limit (at most 1 GB), so a 2 GB container can still start a 1 GB job. cgroup v1 is not read (only the machine's free memory). macOS and Windows read the machine's free memory only. A cgroup's use includes file cache the kernel could free, so the room shown can be lower than what is really usable.
- With systemd (Linux), jobs run in their own user scope, not inside the cgroup of whatever started `ramroom run`. A limit on the caller's cgroup only makes ramroom more careful; it does not limit the job. In Docker or CI, where you want the container's limit to hold the job, use process-group mode (`RAMROOM_NO_SYSTEMD=1`, which is what happens anyway when there is no systemd user manager). In process-group mode a job killed by SIGKILL that ramroom did not send is treated as killed for lack of memory (confirmed by the cgroup's `oom_kill` count when it can be read), so `--restart` works there too.
- The hook on Windows without Git Bash runs under PowerShell and is not tested there yet.
- In Claude Code's Bash tool, a `ramroom` already on your own PATH comes before the plugin's. If you installed ramroom by hand before, remove or update that copy.
