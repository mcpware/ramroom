# Four simultaneous data jobs on a capped Linux laptop

## Protocol registered before the first run

Compare four directly launched jobs (F) with four submissions to the base revision's
`ramroom run --mem 2G` (K). Each agent generates 320 Mi uint32 observations
(1,280 MiB) from its own fixed PCG64 seed and finds the median order statistic in
place. The workload represents an in-memory quantile calculation. Check each
agent's answer across runs. The explicit reservation includes working room and is
an input to the experiment. Start the four commands together from a barrier.
Count wall time from release through exit, including admission. Record failed
exits as time to failure. Keep every attempt, including incomplete attempts.

Run ten consecutive pairs, odd F/K, even K/F. Use an independent scope per arm
to reset PSI and counters, with MemoryMax=6G, MemoryHigh=4800M and MemorySwapMax=0.
MemoryHigh induces reclaim/throttling below the hard cap when all four arrays
overlap. Verify those limits before allocating, including inside each worker.
Reserve 6500M through the host queue. Isolate the process tree, home and state.
Use process-group mode so ramroom's children inherit the scope. A fresh private
daemon starts before K's timing barrier, with empty history, no session reaping
and no external stop targets. Calibrate floor_mb in MiB to host MemAvailable minus
(memory.max minus memory.current) at the start of each K arm. Log those inputs.
Calibration holds only at that instant. Host load can change during a run.

Sample scope memory.pressure (some avg10), memory.current, memory.events oom_kill
and host MemAvailable every 0.2 seconds and at completion. Count elapsed monotonic
seconds at PSI >= 10 using the preceding sample through the last verdict.
Report each agent's elapsed seconds, exits, scoped kernel kills, minimum sampled
scope headroom and host MemAvailable. Scope headroom includes charged cache.
The primary paired endpoint is pressure seconds. Expect fewer with K.
Use an exact one-sided sign test on non-tied pairs (no informative pairs gives
no test). Other outcomes are descriptive. Show paired median F minus K, seeded
1,000-resample paired bootstrap interval and sensitivity after trimming the two
highest and two lowest differences. Ten pairs on one machine on one day limit
inference. Alternating order balances first position but leaves shared host drift.

## Setup and reproduction

The host has a Ryzen 5 PRO 7540U, 12 logical CPUs and 31,466,052 KiB MemTotal.
The experiment targets ramroom `0ebfb76`, built with Go 1.27.4 on Linux/amd64.
The measured binary's SHA-256 is
`0ff21ea05d1d1a420ea1d373f9386edd2164373f9f8ea982ed4aab5f8d5afe04`.
The worker uses NumPy 1.26.4 with one OpenBLAS thread. Each setup record captures
the kernel, Python version and UTC start. The analysis uses NumPy 1.26.4,
pandas 2.3.3 and SciPy 1.15.3.

From a clean checkout with these dependencies, a compatible user systemd
manager, cgroup v2, Bubblewrap and the host ramd command, run:

```sh
go build -o /tmp/rr-team4-evidence-bin ./cmd/ramroom
ramd run --mem 6500M --label rr-evidence -- "$PWD/evidence/campaign.sh" /tmp/rr-team4-evidence-bin
python3 evidence/analyse.py
```

Use an empty records directory for a new campaign. The launcher skips arms with
saved verdicts on resume and retains interrupted attempts under their original
names. Each worker checks its own cgroup before importing NumPy. A private PID
namespace, empty home, read-only program mounts and isolated network keep the
test daemon's view of processes and files local to that arm. Its workload uses
the Linux process-group backend. In the systemd backend the default job launch
creates a separate scope in the configured slice, which would move the worker
outside the experiment scope (internal/plat/linux.go, functions New and Start).

In this revision Linux Memory reads /proc/meminfo and /proc/pressure/memory.
The systemd backend separately checks the selected slice's memory.high or
configured budget in SliceRoomMB. Neither check discovers the current scope's
memory.max. A container or devcontainer exposing host procfs can therefore
report more admission headroom than the kernel allows its cgroup. The per-arm
floor adjustment reproduces the initial capacity only. Ramroom continues to
see host PSI while the observer measures scope PSI.

## Amendment after the first incomplete arm, before any K result

The initial F attempt (records/01-F) reached the external 300 s timeout
(exit 124) before the collector wrote the four verdicts. Its samples survive
through 299.34 s. Keep it outside the paired test and disclose it separately.
The initial 4,800 MiB soft limit subjected the anonymous working set to
sustained reclaim before the data job could finish. For the complete series,
set MemoryHigh to exactly the sum of the four input arrays, 5,120 MiB, leaving
the interpreter and process overhead to create pressure. Restart from pair 1
with the same workload, 6 GiB hard cap, swap limit, endpoints, order, analysis
and 300 s timeout. The 5,120 MiB setting was chosen after observing the failed
F arm. The first complete F arm will be in records/01-F-retry.

## Results on 28 November 2026

K spent fewer seconds at scoped PSI some avg10 ≥ 10 in 8 of 10 completed pairs.
It spent longer above the threshold in pairs 1 and 2. The one-sided exact sign
test gives **p = 0.0546875** (8 wins, 2 losses, 0 ties). The median paired
reduction was **3.30 s**, with a paired bootstrap 95% interval of **−0.55 to
4.14 s**. This small sample leaves the direction uncertain at the 5% level.
Trimming the two highest and two lowest differences leaves a 3.30 s median
among six pairs (six wins, p = 0.015625). Trimming removes both losses, so the
full ten pairs determine the conclusion.

All 80 workers returned the expected seed-specific result across the series,
and each arm recorded zero scoped OOM kills. Across ten pairs, K was faster
on mean time to verdict in four. The median paired change in mean verdict time
was **1.12 s longer with K**. All ten F arms crossed memory.high (2,272–9,775
events per arm). K had zero memory.high events in all ten arms, including the
two where it spent longer at elevated PSI. The scope counter measures stalls
from multiple causes. The recorded counters do not identify a unique cause
of the stalls in those two K arms.

Each time is measured from the common start barrier, including queue wait.
The first four-number column follows agents 1–4, as does the exit-code column.
The last two columns give minimum sampled available memory in MiB, scoped and
host respectively. Rows are grouped F then K for comparison. Execution order
was F/K for odd pairs and K/F for even pairs.

| Pair | Arm | PSI ≥ 10 (s) | Time to verdict A1 / A2 / A3 / A4 (s) | Exit codes | OOM kills | Scope headroom (MiB) | Host available (MiB) |
|---:|:---:|---:|:---|:---|---:|---:|---:|
| 1 | F | 8.17 | 8.84 / 9.67 / 12.20 / 10.97 | 0 / 0 / 0 / 0 | 0 | 944 | 10467 |
| 1 | K | 14.76 | 11.17 / 11.72 / 20.78 / 20.10 | 0 / 0 / 0 / 0 | 0 | 3522 | 12567 |
| 2 | F | 3.69 | 7.80 / 6.06 / 7.00 / 6.26 | 0 / 0 / 0 / 0 | 0 | 952 | 11066 |
| 2 | K | 8.03 | 6.43 / 7.04 / 7.11 / 12.64 | 0 / 0 / 0 / 0 | 0 | 2223 | 12198 |
| 3 | F | 3.35 | 7.56 / 5.91 / 6.33 / 6.23 | 0 / 0 / 0 / 0 | 0 | 949 | 11073 |
| 3 | K | 0.00 | 10.88 / 7.79 / 8.10 / 12.54 | 0 / 0 / 0 / 0 | 0 | 3523 | 12664 |
| 4 | F | 3.49 | 7.54 / 6.08 / 6.44 / 5.86 | 0 / 0 / 0 / 0 | 0 | 955 | 10998 |
| 4 | K | 0.00 | 3.40 / 6.73 / 7.70 / 3.74 | 0 / 0 / 0 / 0 | 0 | 3276 | 12166 |
| 5 | F | 3.70 | 5.41 / 5.80 / 7.86 / 5.75 | 0 / 0 / 0 / 0 | 0 | 954 | 10990 |
| 5 | K | 0.00 | 8.48 / 12.92 / 9.01 / 8.46 | 0 / 0 / 0 / 0 | 0 | 2224 | 12372 |
| 6 | F | 6.11 | 8.22 / 7.78 / 8.00 / 10.13 | 0 / 0 / 0 / 0 | 0 | 945 | 10227 |
| 6 | K | 0.00 | 2.98 / 3.62 / 7.83 / 7.23 | 0 / 0 / 0 / 0 | 0 | 3524 | 13130 |
| 7 | F | 4.58 | 6.13 / 8.60 / 6.73 / 7.42 | 0 / 0 / 0 / 0 | 0 | 956 | 10370 |
| 7 | K | 0.00 | 10.51 / 7.14 / 7.26 / 6.84 | 0 / 0 / 0 / 0 | 0 | 2224 | 12213 |
| 8 | F | 3.11 | 5.19 / 6.00 / 6.33 / 7.31 | 0 / 0 / 0 / 0 | 0 | 954 | 11080 |
| 8 | K | 0.00 | 6.83 / 3.61 / 3.91 / 7.14 | 0 / 0 / 0 / 0 | 0 | 3523 | 13376 |
| 9 | F | 3.24 | 5.29 / 5.93 / 6.77 / 7.45 | 0 / 0 / 0 / 0 | 0 | 951 | 11118 |
| 9 | K | 0.00 | 5.98 / 6.57 / 10.91 / 10.38 | 0 / 0 / 0 / 0 | 0 | 3524 | 12592 |
| 10 | F | 3.25 | 7.40 / 5.73 / 6.22 / 5.79 | 0 / 0 / 0 / 0 | 0 | 954 | 11094 |
| 10 | K | 0.00 | 2.91 / 6.71 / 3.98 / 6.51 | 0 / 0 / 0 / 0 | 0 | 3271 | 12378 |

The earlier 4,800 MiB attempt is separate. Across 417 samples covering 299.34 s
it spent 295.28 observed seconds above threshold, with zero sampled OOM kills.
Minimum sampled scope headroom was 1,090 MiB, and minimum host available was
11,161 MiB. Individual completion times and exit codes are unavailable for this
attempt. Its raw record remains in [01-F](records/01-F/).

One shared Linux laptop, one day, a generated workload, explicitly declared
reservations and a deliberately throttled no-swap scope limit the inference.
The threshold uses a 10-second moving average, and several arms finished within
ten seconds. Sampling can miss brief peaks. Other activity can affect host PSI,
host admission headroom and wall time in both arms. Pair 1's K admission log
records a wait on elevated host PSI. Adjacent pairs can share host conditions,
so the sign test and bootstrap independence assumption is approximate.
The records support inspection of pressure and latency for this setup.
Zero OOM kills in both arms leave OOM prevention untested by this comparison.

[All attempts](records/) · [Analysis](analyse.py) · [Collector](collect.py)
