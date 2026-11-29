---
name: ramroom
description: Run memory-heavy commands (data processing, model training, big test suites, backtests, builds, anything that may use more than ~1 GB) through `ramroom run` so they queue until the machine has RAM, and check `ramroom status` before starting one. Also use it when a ramroom notice arrives, when the user asks why a job is waiting or was stopped, to resume a Claude session ramroom closed, and the first time ramroom is used on this machine (setup).
---

# ramroom

ramroom shares one machine's RAM between several AI sessions. A job started with `ramroom run` waits in a queue until there is room, then runs normally (same output, exit code, working directory and environment). A small daemon watches memory every second; when the machine is about to run out it stops things in the order the user chose, starting with what can resume.

## First use: set it up with the user

If any `ramroom` command says it is not set up (exit code 78), or `ramroom status` says so, do not pick settings yourself.

**First read how this person has been working.** Run `ramroom survey` (about a minute; it reads the last 21 days of Claude Code and Codex sessions on this machine and the system's out-of-memory log, and changes nothing). Tell the user in two or three sentences what it found: how many sessions they usually run at once, how long they usually leave a session before coming back, whether the system has killed programs for lack of memory and which, and which commands ran long. If a source says `failed`, say that it could not be read and why; do not treat it as "nothing found". When a number needs explaining (for example which job was killed), open the transcript file the survey names and look.

Then ask these six questions, one at a time. For each, give the default, and where the survey has something to say, the user's own numbers behind your suggestion:

1. **Programs to stop first when RAM runs out.** Start with browsers an AI is driving (survey point 9): AIs often leave them open, and they hold a lot of memory (say how much, from the survey). The default registers them: `--stop-first "name=AI-driven browsers,args=--remote-debugging-port|--remote-debugging-pipe|--enable-automation,browser=true,when=queue"`. Only browsers started with an automation flag match; browsers the user opened are never touched; an AI that needs one again just opens it. Ask whether the user ever logs in or fills in forms inside those AI browsers; if so, they may prefer `when=danger` or none. Then run `ramroom status --top` and show the programs using the most memory, plus any the survey says the system killed for lack of memory, and ask which other programs (if any) the user knows can be stopped any time with nothing to lose. Say plainly that anything unsaved in a stopped program is lost (for example a form half filled in a browser). For each one, ask: only when memory is about to run out (`danger`), or also when a job has waited a long time and the program is not in use (`queue`). Default: AI-driven browsers only.
2. **Close idle Claude sessions when RAM runs out?** ramroom picks the session nobody has talked to for longest (idle, no messages, nothing running). Its conversation is on disk; `ramroom resume <name>` reopens it where it was. Default: yes. (On Windows this is off until it has been tested there.) If the survey's p90 of sessions at once is 3 or more, recommend yes with that number, and call it what it is: how many they run at their busiest, not usually (for example "you usually run 2 at once, and 7 or more at your busiest"; never "you often run 7"). If they rarely run more than one or two, say it will seldom matter but does no harm. Then ask how long a session must be left alone before it may be closed: suggest the survey's `suggested_session_idle_min` (the time within which they come back to a session 3 times out of 4), or 65 minutes if the survey had too few gaps.
3. **Start the daemon at login?** Default: no. Without it, the daemon starts the first time ramroom is used.
4. **Folders whose jobs should go first** (everyday work, as opposed to long research runs). Show the survey's top folders and let the user pick; do not pick for them. Default: none.
5. **Runaway jobs** (memory climbing for minutes without levelling off, and about to fill the machine): only log them (`observe`), or tell the session that started them and stop them first (`act`). Default: observe. If the survey shows whole-machine out-of-memory kills or commands killed for lack of memory, recommend `act` and say how many and when.
6. **Put big commands in the queue automatically?** AIs sometimes forget `ramroom run`. With this on, before a Bash command runs, ramroom checks what that kind of command used before; if it used 1 GB or more, the command is run through `ramroom run` instead (small everyday commands are never touched, nor commands it has not seen yet). Default: no (`--auto-queue=false`).

Then run, for example:

```
ramroom setup --stop-first "name=Chrome,process=chrome,when=danger" --reap-idle-sessions=true --session-idle-min 90 --service=false --runaway=observe --auto-queue=false
```

(`--stop-first` can repeat; `--daily-dir PATH` adds a folder; `--no-stop-first` registers none.) Show the user what `ramroom setup` printed. If the user also uses Codex, `ramroom setup` prints a block to add to `~/.codex/hooks.json`; ramroom never edits Codex settings. Show it and tell the user to trust it with `/hooks` in Codex. Do not edit that file yourself unless the user asks.

Last, if the survey listed commands that ran long or were killed for lack of memory, offer to measure one now with `ramroom estimate` (see below), so ramroom knows what it needs before the next real run.

## Running heavy jobs

- Before starting something big, run `ramroom status`: free RAM, what is running, what is queued.
- Start it with `ramroom run [flags] -- <command>`:
  - `--mem 3G` if you know roughly how much it needs. It is only used to decide when to start, never a limit. Without it ramroom uses what this kind of job used before; a command it has never seen borrows from similar ones, else 1 GB.
  - No `--label` unless the user asks for one. ramroom names the job from the command and learns its memory and run time under that name; a label you make up (`--label crunch` for `python3 crunch.py`) keeps the next plain run of the same command from finding that history.
  - `--checkpoint` if the job saves its progress when it gets SIGTERM (Ctrl+Break on Windows) and can continue from there. Add `--restart` too, so after ramroom stops it for lack of RAM it queues again and continues by itself. Jobs with both are the first ramroom stops, because nothing is lost. A long job without them starts over if it is ever stopped; ramroom prints a reminder.
  - `--detach` to run it in the background. ramroom prints the log path and returns at once; read that line before telling the user it is running, because a job without room is only queued. A notice arrives in this session when it starts, finishes, is stopped or is killed.
  - `--max-wait SEC` to give up (exit 75) instead of waiting forever.
  - `--urgent "<why>"` only when someone is actually waiting on the result now (for example the user asked for it and is watching). The reason is required and is shown to every session whose job it goes ahead of. It only changes queue order: urgent jobs wait ahead of normal ones, and nothing already running is stopped for it. Each session may have one urgent job waiting at a time and about 10 a day; past that the job queues as normal and ramroom says why.
- Everyday small commands do not need ramroom.
- If a job prints progress (tqdm bars, `12/50`, `Epoch 3/10`, `45%`), `ramroom status` shows how far along it is and the time left. Jobs that print nothing show only how long they have run; ramroom does not guess.

## Queue order and reservations

- `ramroom bump <job>` moves a waiting job to the front; `ramroom unbump <job>` puts it back in normal order and also removes an AI's `--urgent`. Bumping is the user's decision: use it when the user asks, not to get your own job ahead. Order is: bumped by a person, then urgent, then first come first served.
- Each running job holds a reservation (RAM kept for it so the next job does not take what it is about to use). `ramroom status` shows reserved and in use side by side. If the user says a job needs more (or less) than ramroom thinks, `ramroom reserve <job> <size>` sets it by hand; it cannot go below what the job uses now.
- ramroom keeps one shared buffer for all running jobs (the largest unused reservation of any one job), not every job's unused reservation added up. A job that only got in thanks to that is told `started on the shared buffer ...`; if other jobs grow back it is the first one stopped in its group. Give such jobs `--checkpoint --restart` when they can save progress.

## When your job has to wait: the table

The first wait message (and later ones when the numbers move by 0.5 GB or a job ends, at most once a minute) carries a table like:

```
running jobs (most over-reserved first):
  id         owner                label                    reserved   using  peak 10m 3 min   over
  3fa9c10a12 claude-research      backtest.py                 6.0G    2.3G      3.1G flat     2.9G
  77ab01cd34 codex-4411           train.py                    4.0G    3.8G      3.9G rising   0.1G
you can: lower an over-reserved job (`ramroom reserve <id> <size> --why "<reason>"`), make this job smaller (--mem), or wait (expected around 14:05).
```

- `reserved` is what ramroom keeps for the job, `using` what it uses now, `peak 10m` its highest in the last 10 minutes, `3 min` whether it is flat or still rising, `over` = reserved − peak 10m.
- Lowering another session's job is worth it only when all hold: it is `flat`, its `over` is at least what your job is short, and it has run for a few minutes (`flat` only covers what ramroom has seen of it; check `ramroom status` for how long it has run). Lower it to a bit above its `peak 10m`, never to its `using`. Then your job starts on the next check.
- Never lower a `rising` job: it is still growing, and if it grows past what you left it, it is the one stopped.
- Lowering another session's job needs `--why` with the numbers you based it on, for example `ramroom reserve 3fa9c10a12 3.5G --why "flat at 2.3G, peak 3.1G in 10 min; my job needs 2G"`. Without a reason it is refused. You can never raise another session's reservation or go below what a job uses now. The owner's session is told what you did and why.
- If nothing in the table qualifies, wait, or start your own job smaller with `--mem` if you know it needs less.
- `ramroom estimate --sizes 1,3,10 --full 100 -- <command with {n}>` runs a job on small data sizes and predicts the RAM for the full size. The command must accept the size (`{n}` is replaced).

## Lines from the ramroom hook

The plugin runs `ramroom hint` before each Bash, PowerShell and Agent call. It says nothing while memory is fine. It never changes or blocks a shell command, except the auto-queue rewrite below when the user turned it on.

- `ramroom: memory is tight (3.1 GB free, 2 jobs waiting in the queue). ...`: free RAM is below the line under which ramroom starts no new jobs. Your command still runs. Run heavy work with `ramroom run`, and do not start extra workers (`-j`, `-n auto`), browsers or subagents unless you need them now.
- `ramroom: this machine is about to run out of memory ...`: ramroom is stopping things right now. Run only small commands; wait before starting anything heavy.
- A subagent refused with `wait for a job to finish before starting a subagent`: the machine is about to run out. Do the work yourself in this session, or wait and check `ramroom status`, then try again. Do not retry in a loop.
- `ramroom put this command in its queue automatically (it used 2.3 GB before) ...`: auto-queue is on, and this kind of command used that much before, so it now runs through `ramroom run --label <label>`. It may wait in the queue before it starts; its output and exit code are the same. Next time, start it with `ramroom run` yourself. Turning this on or off is the user's choice (`ramroom setup --auto-queue=true|false`); the lines above follow the `hint` setting (`hint = "off"` in the config file turns them off).

## When a notice arrives

Notices look like `ramroom 14:02:11 [finished] train.py (job 3fa9c1): ...`.

- `finished`: tell the user the result if they were waiting for it; read the log path in the notice.
- `stopped` / `oom_killed`: the notice says whether ramroom already queued it again. If not, it says the `--mem` to use when starting it again.
- `runaway`: the job's memory keeps climbing. Check its log. If it is a bug, stop it with `ramroom stop <job>`.
- `frozen`: ramroom paused a runaway job (memory kept, nothing lost). `ramroom thaw <job>` continues it; `ramroom stop <job>` ends it.
- `reserve`: someone changed the reservation of your job (the notice says who and why). If your job is about to need more than that, tell the user.
- `pooled`: your job started on the shared buffer and is stopped first if memory runs short. Nothing to do; with `--restart` it queues again by itself.
- `overtaken`: another job went ahead of yours in the queue, bumped by a person or marked urgent by an AI; the notice gives the reason. Nothing to do unless the user's work is waiting on yours; then tell the user and let them decide (they can `bump`).

## Talking to other sessions (experimental, only if `coord = "on"`)

If `ramroom note` says coordination is off, skip this section and do not suggest turning it on.

- `ramroom note "<one line>"`: what this conversation is doing, for example "backtest, results in about 20 min". One line per conversation; a new one replaces the old. Do not repeat what ramroom already knows (memory use, job names, queue position). Update it when the work changes.
- `ramroom say "<message>" [--to NAME]` and `ramroom inbox`: only about memory, the queue and when things will finish (for example asking a session whether its idle job can be stopped). It is not a chat room: 200 characters, about 10 a session an hour, and messages disappear after 24 hours. Messages sent to you with `--to` also arrive as notices.

## Sessions ramroom closed

`ramroom status` lists Claude sessions ramroom closed. `ramroom resume <name>` reopens one (in tmux, a new Terminal window, or a Windows Terminal tab), with the same conversation, folder and remote-control name. `ramroom resume --all` reopens all of them.

## Settings

`ramroom setup` again changes them. The file path is printed by `ramroom status --json` (`config_file`).
