# ramroom

Run ten Claude Code and Codex sessions on one laptop without it freezing, and without the kernel killing the wrong thing.

ramroom is a small program that shares one machine's RAM between several AI coding sessions (Claude Code, Codex, or plain terminals). Heavy commands wait in a queue until there is room, and the AI is told roughly when its turn comes. When memory is about to run out, ramroom stops things in an order you chose, starting with what can be reopened: browsers an AI forgot to close, idle sessions, jobs that can resume. Background jobs report back to the session that started them.

It has run on my own laptop since 16 November 2026: 25,868 agent jobs from 378 sessions, see [Real numbers](#real-numbers).

One Go binary. Linux, macOS and Windows. MIT.

![A training job waits while another session's 7 GB backtest runs, is told when its turn comes, then starts by itself](docs/demo.gif)

<sub>Simulated demo: a test setting fixes free RAM at 13 GB so the queue is the same every time; the commands, messages and waiting are real ramroom. Recorded with [vhs](https://github.com/charmbracelet/vhs) from [`docs/demo/demo.tape`](docs/demo/demo.tape).</sub>

Another session is already running a 7 GB build, so this test run waits its turn instead of pushing the machine under:

```
$ ramroom run --mem 7G -- go test ./...
ramroom: queued (#1) go test: not enough RAM: 13349 MB free − 7166 MB reserved by running jobs, not used yet (shared buffer) − this job 7168 MB = -985 MB, must keep ≥4097 MB
ramroom: waited 36 s, starting now: go test
ok  	github.com/mcpware/ramroom/cmd/ramroom	0.006s
ok  	github.com/mcpware/ramroom/internal/daemon	0.219s
...
```

## Why

Agents are cheap while they think and expensive when they run things. Four sessions each decide to run the test suite, a backtest and a build at the same minute. Nobody is over their own limit, and the machine still runs out. Linux freezes for minutes and then the kernel kills the biggest process it can find, which is usually the terminal all your agents live in. macOS swaps until the disk fills. Windows refuses to allocate and things crash at random.

The fix people reach for is a fixed limit ("max 2 heavy jobs"). That wastes RAM when the jobs are small and still runs out when they are big. ramroom admits each job by what that kind of job actually used the last few times, and by what is free right now.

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

## Real numbers

From the Python version of ramroom (then called ramd) on my own laptop (30 GB RAM, Linux), 16 to 27 November 2026, with many Claude Code and Codex sessions running data jobs side by side:

| | |
|---|---|
| jobs run through ramroom | 25,868, started by 378 different owners, nearly all Claude Code and Codex sessions |
| jobs that peaked over 1 GB / over 4 GB | 2,426 / 451 (largest 15.9 GB) |
| jobs that had to wait | 2,218 (median wait 56 s) |
| times free RAM fell under 2 GB | 3 episodes. Twice ramroom made room in time and the kernel killed nothing. On 23 November one job grew to 19 GB faster than ramroom could free memory, and the kernel killed it and 2 other processes. The laptop never needed a reboot |
| idle Claude sessions closed to make room | 44; 12 sessions reopened with `ramroom resume` |

The script that produces these numbers from ramroom's own log is in the machine-coordination repo (`analysis/實戰統計.py`). Test runs are counted separately and left out.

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

## Where the design comes from

Almost nothing in ramroom is new. Each rule was taken from a paper, the kernel or OS documentation, or another tool's source, and then checked against my own laptop's log. Where a number is my own judgment and not from a source, it says so. Quotes below were re-read from the original on 27 and 28 November 2026.

**Measuring free memory**

| What ramroom does | Where it comes from |
|---|---|
| Linux: reads `MemAvailable`, not "free + cached" | Kernel docs ([proc.rst](https://docs.kernel.org/filesystems/proc.html)): "An estimate of how much memory is available for starting new applications, without swapping." The [commit that added it](https://github.com/torvalds/linux/commit/34e431b0ae398fc54ea69ff85ec700722c9da773) (Rik van Riel, 2014) says adding up free and cached "is pretty much guaranteed to be wrong today." |
| Linux: "struggling" means PSI memory `some avg10` | Kernel docs ([psi.rst](https://docs.kernel.org/accounting/psi.html)): "the share of time in which at least some tasks are stalled". The threshold of 10 is what I had used on my laptop since 7 November; not benchmarked. |
| Windows: reads `ullAvailPhys` | Microsoft ([MEMORYSTATUSEX](https://learn.microsoft.com/en-us/windows/win32/api/sysinfoapi/ns-sysinfoapi-memorystatusex)): "the sum of the size of the standby, free, and zero lists." The "struggling" signal is commit charge over commit limit ([PERFORMANCE_INFORMATION](https://learn.microsoft.com/en-us/windows/win32/api/psapi/ns-psapi-performance_information)). The 90% is my judgment; I found no other tool's number to compare with. |
| macOS: free + speculative + purgeable + file-backed pages | The same approximation [hostslot](https://github.com/ryusenkei-inc/hostslot) and [coreslot](https://github.com/core-slot/coreslot) use. Apple does not document a "free memory" figure that matches Activity Monitor, so this is an approximation. |
| macOS: "struggling" means the compressor is 60% full | [membrake](https://github.com/DivMode/membrake) starts freezing at 60% occupancy; the kernel declares memory exhausted at 98% ([oomguard](https://github.com/trentshaines/oomguard) README). ramroom does not use macOS's memory-pressure level because membrake and oomguard both measured it reading normal while the Mac was thrashing. |
| Danger floors of about 13% and 7% of RAM | The values my laptop had used since 7 November (4 GB and 2 GB on 30 GB, taken from an earlier browser memory guard of mine), scaled to other sizes. Judgment, not benchmarked. |

**Deciding when a job may start**

| What ramroom does | Where it comes from |
|---|---|
| Admit by free memory, never by a fixed "max N jobs" | None of the systems I read limit memory by job count: Borg, Kubernetes, Slurm, hostslot, coreslot. Slurm's docs on [backfill](https://slurm.schedmd.com/sched_config.html): strict ordering "typically results in significantly lower system utilization." |
| A job may jump the queue only if it does not delay the first one's expected start | ramroom works out when the first job should start (running jobs end after their kind's longest of the last 20 runs). A job behind it may start early if it fits and either ends before then, or still leaves the first job its room at that time. If that time is unknown, only jobs up to 2 GB that leave the first job its room. Once the first job has waited 20 minutes, nobody jumps it (except the ≤256 MB fast lane). This is EASY backfill as in Slurm's rule: start a lower-priority job only "if doing so does not delay the expected start time of any higher priority jobs." The 20 minutes is clearway's `head_max_wait`, a judgment call. |
| Reserve the 90th percentile of the last 20 peaks of that kind of job | coreslot does the same (p90 of the last 20 runs). Percentile by the [nearest-rank method](https://en.wikipedia.org/wiki/Percentile#The_nearest-rank_method), so the reservation is always a peak that really happened. |
| After 10 minutes the reservation follows the job's recent peak, and grows at once if the job goes over | Google's Borg paper ([Verma et al., EuroSys 2015](https://research.google/pubs/large-scale-cluster-management-at-google-with-borg/), §5.5): "after 300 s, to allow for startup transients, it decays slowly towards the actual usage plus a safety margin. The reservation is rapidly increased if the usage exceeds it." |
| `--mem` is a guess for queueing, not a limit | Declared sizes are often wrong: in the production cluster [Quasar](http://csl.stanford.edu/~christos/publications/2014.quasar.asplos.pdf) (ASPLOS 2014) looked at, "most workloads (70%) overestimate reservations by up to 10x, while many (20%) underestimate reservations by up to 5x" (shown for compute, "similar for memory"). In my own log, the earlier Python ramd killed 300 jobs for going over a limit of "past peak × 1.5", and 135 of those limits were under 300 MB (`analysis/上限殺細job.py`). |

**When memory runs out**

| What ramroom does | Where it comes from |
|---|---|
| No hard limit per job; when short, stop the job furthest over its reservation | Google [Autopilot](https://dl.acm.org/doi/10.1145/3342195.3387524) (EuroSys 2020): a soft-limit task "is permitted to claim more memory than its limit, but if the overall RAM utilization on a machine is too high, the Borglet starts to kill tasks that are over their limit". Soft limits had a relative OOM rate of 0.019 per task-day against 0.069 for hard limits. Kubernetes [node-pressure eviction](https://kubernetes.io/docs/concepts/scheduling-eviction/node-pressure-eviction/) evicts first the pods "where the usage exceeds requests". Borg: a task that exceeds its limit "will be the first to be preempted if resources are needed." |
| A stop order by class, cheapest to lose first | Borg (§5.5, §6.2) kills "non-prod tasks, never prod ones", and when a machine runs out "the Borglet immediately terminates tasks, from lowest to highest priority". Kubernetes has three QoS classes for the same reason. Google's [2019 Borg trace study](https://www.cs.cmu.edu/~harchol/Papers/EuroSys20.pdf) found "the top 1% of jobs consume over 99% of resources", which is why everyday commands run straight through and only heavy jobs queue. |
| Ask first (SIGTERM, 60 s), then force | earlyoom does the same: SIGTERM first, SIGKILL only when memory drops further ([README](https://github.com/rfjakob/earlyoom)). On Windows a group of processes can only be asked to stop with Ctrl+Break: Microsoft's [GenerateConsoleCtrlEvent](https://learn.microsoft.com/en-us/windows/console/generateconsolectrlevent) says Ctrl+C "cannot be limited to a specific process group." |
| Tell the kernel what to kill first (Linux): stop-first programs 1000, idle sessions 800, ramroom jobs 500 to 600, runaways 1000 | Kernel docs ([proc.rst](https://docs.kernel.org/filesystems/proc.html), oom_score_adj): "The value of /proc/<pid>/oom_score_adj is added to the badness score before it is used to determine which task to kill", range -1000 to +1000. Runaways get 1000 because of 23 November on my laptop: the kernel killed an idle Claude session (adjusted to 800, using 318 MB) before the 19 GB process that caused the shortage (not adjusted), then an innocent ramroom job, and only 79 seconds later the real cause (`journalctl -k`). |
| Count the whole process tree | Linux cgroup v2 ([cgroup-v2.rst](https://docs.kernel.org/admin-guide/cgroup-v2.html)): `memory.current` and `memory.peak` cover "the cgroup and its descendants". Jobs run in a `systemd-run --user --scope` unit. Windows Job Objects track "the peak memory usage of all processes currently associated with the job" ([docs](https://learn.microsoft.com/en-us/windows/win32/api/winnt/ns-winnt-jobobject_extended_limit_information)). macOS has neither, so ramroom uses process groups, as hostslot and coreslot do. |
| Jobs may not use swap (Linux, `MemorySwapMax=0`) | systemd sets cgroup `memory.swap.max` ([systemd.resource-control](https://www.freedesktop.org/software/systemd/man/latest/systemd.resource-control.html)). Found the hard way on 17 November: on a laptop with 2 GB of swap, a job over its share slid into swap and dragged everything down instead of being stopped. |
| Notice when the kernel killed a job | Exit status 137: Bash reports death by signal N as 128+N ([manual](https://www.gnu.org/software/bash/manual/html_node/Exit-Status.html)), and SIGKILL is 9. On Windows the equivalent record is Event ID 2004, "Windows successfully diagnosed a low virtual memory condition" ([Microsoft](https://learn.microsoft.com/en-us/troubleshoot/windows-server/performance/troubleshoot-application-service-memory-leaks)). |

**Runaway jobs**

| What ramroom does | Where it comes from |
|---|---|
| Look at how fast a job grows, not only how big it is | Other tools do this in different ways. [oomph](https://github.com/AVGVSTVS96/oomph) pauses the job growing faster than 200 MB a minute once it is over 1 GB. [agent-jobq](https://github.com/AmirrezaYousefzadeh/agent-jobq) freezes "the job that grew fastest in the last 5 min if it holds more than 20 GB". Meta's [oomd](https://github.com/facebookincubator/oomd) ranks by size, then by growth (current usage over a decayed average, at least 1.25x). oomguard warns when memory will be full "at the last 10 s fill rate". |
| Three conditions together: grew every minute for 3 minutes, by at least 1 GB, and at that rate would fill free memory within 10 minutes | Speed alone does not separate runaways from normal big jobs. In 26,640 normal jobs from my laptop (counted 27 November 2026), jobs that used over 1 GB grew at a median 1.1 GB a minute (`analysis/失控門檻.py`). Caveat: the log only has each job's peak and run time, so that is an average, not per-second growth. The 3 minutes, 1 GB and 10 minutes are my judgment, not tested on a real runaway. That is why ramroom only logs runaways by default. |
| Watch processes an AI session started without ramroom | The 19 GB process on 23 November was started by a Claude session directly, not through ramroom. ramroom now also checks every process whose parent is a Claude or Codex process, every 5 seconds. |
| Pause rather than kill (Linux, macOS) | oomph, memguard and membrake pause with SIGSTOP; agent-jobq uses the cgroup freezer. Pausing stops the growth, but the memory stays in use, so ramroom still stops a paused job if the machine is in danger. |

**Sessions, browsers and notices**

| What ramroom does | Where it comes from |
|---|---|
| Close idle Claude sessions and reopen them with their history | Claude Code's [`--resume <id>`](https://code.claude.com/docs/en/cli-reference) reopens a session by ID, and [`CLAUDE_CODE_SESSION_ID`](https://code.claude.com/docs/en/env-vars) tells each command which session started it. Each closed idle session gave back a median 337 MB on my laptop. Which sessions are open is read from `~/.claude/sessions/`, which is not documented. |
| Recognise AI-driven browsers by their launch flags | Read in each tool's source: [Puppeteer](https://github.com/puppeteer/puppeteer/blob/main/packages/puppeteer-core/src/node/ChromeLauncher.ts) adds `--enable-automation` and `--remote-debugging-pipe` or `--remote-debugging-port`; [chromedriver](https://chromium.googlesource.com/chromium/src/+/refs/heads/main/chrome/test/chromedriver/chrome_launcher.cc) adds `enable-automation` and `remote-debugging-port`; [Playwright](https://github.com/microsoft/playwright/blob/main/packages/playwright-core/src/server/chromium/chromium.ts) adds `--remote-debugging-pipe`. A browser you open yourself has none of these. |
| Push notices into the session that owns the job | Claude Code [plugin monitors](https://code.claude.com/docs/en/plugins-reference): "A monitor is a shell command that runs in the background for the whole session. What it prints reaches Claude as notifications". Claude Code marks monitors experimental. |

## Similar tools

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

0.1.0. The Go version passes its tests and end-to-end checks on Linux (with and without systemd), Windows and macOS. It replaces a Python version that has run on my laptop since 16 November 2026. Expect rough edges; issues welcome.

## License

MIT
