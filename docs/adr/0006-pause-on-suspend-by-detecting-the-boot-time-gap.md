# Pause on suspend by detecting the boot-time gap

`CLOCK_MONOTONIC` freezes while the machine is suspended (ADR-0004), so the measurement already excludes lid-closed time. But the **Focus Block** keeps its running status: on resume the user lands back in the same block, and the target timer — armed on the same monotonic base — fires late, after hours of sleep. We want the block to come back **Paused**, waiting for an explicit resume, without a resident process and without a root-owned hook.

Each **Span** therefore also records `CLOCK_BOOTTIME`, which keeps advancing while the machine is suspended. At the first read after resume, if the boot-time delta outgrew the monotonic delta by more than a small tolerance, a suspend happened. Because monotonic did not move during the gap, the current monotonic reading *is* the suspend instant: the open span is closed there, the block is marked **Paused**, and a "paused during suspend" notification fires. The checks run in this order — suspend, then pause, then target — so a late timer can never advance a block that was asleep.

## Considered Options

- **A `systemd-sleep` hook** in `/usr/lib/systemd/system-sleep/` that runs `pd pause` before sleeping. Fits the behaviour but not the cost: it runs as root, `user.slice` is frozen while hooks run so they must not talk to user services (and `pd pause` cancels a `systemctl --user` timer), and `systemd-sleep(8)` calls such scripts *"intended for local use only and should be considered hacks"*.
- **A logind inhibitor lock.** Needs a resident process, contradicting ADR-0002.
- **Do nothing.** The v1 behaviour: the block survives the nap and the timer fires late.
- **Boot-time gap detection.** Reuses the clocks already stored, needs no privileged file, and records the pause at the exact suspend instant.

## Consequences

The pause lands on the first poll after resume, about a second late, which is invisible to the user. It requires a third clock reading (`CLOCK_BOOTTIME`) on every span and a new `Boottime` method on the clock interface. Every entry point that can observe time — `pd status`, `pd notify`, the TUI tick — must reconcile the suspend before it evaluates the **Target**, or a timer firing right after resume could advance a block that was actually asleep.
