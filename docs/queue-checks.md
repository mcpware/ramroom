# What happens when three agents start at once?

A laptop reports 10 GiB free. Keep 4 GiB for the system. Three agents ask to run before the first job has allocated memory. How many can start?

| Each asks for | v0.2.0 | Current source |
|---|---:|---:|
| 6 GiB | 1 | 1 |
| 6 GiB with both checkpoint and restart enabled | 3 | 1 |
| 3 GiB | 3 | 2 |

These are admission decisions with simulated readings and real registration logic. They measure neither speed nor crashes. Run from the repository root with Go installed.

```sh
go test -count=1 -v ./internal/runner ./internal/state ./internal/daemon ./internal/sessions -run 'Test(StartupBurst|RecoverySpacing|StableOverestimate|StableJobReleasesQueue|CPUWait|BackgroundFloor|DraftGuard|IdleCodexChecks|QueueStarved)$'
```

## What if an agent asks for too much?

A job asks for 8 GiB and uses 2 GiB steadily. After a minute of stable readings, the queue gradually reduces the charge. After two minutes it counts 3 GiB, including the 2 GiB already in use. Another job can use the remaining 5 GiB. The board shows the extra amount held across jobs. Individual reservations still serve as the emergency reference.

- Each new job holds its unused reservation for at least 30 seconds and until a positive reading arrives. Established jobs share the largest remaining charge. Restartable checkpoint jobs then stop contributing. Small jobs on the fast lane and configured daily work retain their exceptions.
- Early savings require at least seven samples, gaps of at most 15 seconds, and a range below 100 MiB. The target is 1.5 times the observed peak with a 512 MiB minimum, capped at the reservation. Growth or stale readings can restore the charge. The usual ten-minute policy still applies afterwards.
- For ten seconds after high memory pressure, normal starts wait at least three seconds after pressure and between starts. Small fast-lane commands keep their usual emergency checks.
- A job can still grow late. Already running jobs cannot be unstarted. The timings are engineering choices and need real workload measurements.

## Optional Linux settings

Add either line to the top level of config.toml and restart the daemon after work drains. Both default to zero, which disables the check.

```toml
background_cpu_psi = 25
background_free_mb = 4096
```

Normal background work waits when CPU contention reaches the configured Linux PSI some avg10 percentage, or the filesystem containing Ramroom's state has less free space than the configured MiB. A missing reading also waits. These checks do not reserve disk space or inspect other output drives. Human, urgent, daily, restart and fast-lane requests bypass them.

If idle Codex recovery is enabled, Ramroom also checks the visible tmux editor before closing a candidate. Only a recognized empty prompt qualifies. The editor text stays in memory and is never logged. Unknown layouts and placeholders can keep idle sessions open. Save drafts before detaching because screen checks cannot guarantee recovery.

Design references include [Claude Load](https://github.com/Gerrux/claude-load), [Membrake](https://github.com/DivMode/membrake), [Robosled](https://github.com/robosled/robosled), [Hostslot](https://github.com/ryusenkei-inc/hostslot) and [Hibernaut](https://github.com/abdulhaseeb7603/hibernaut).
