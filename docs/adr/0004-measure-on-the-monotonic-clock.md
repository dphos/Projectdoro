# Measure span duration on the monotonic clock

A **Span** records its wall time, its `CLOCK_MONOTONIC` reading and the machine's `boot_id` when it opens; its **Duration** is the difference between monotonic readings, not wall times. Linux does not advance `CLOCK_MONOTONIC` while the machine is suspended, so a closed lid stops the measurement with no process watching for it.

## Considered Options

- **Wall clock only.** A span that straddles a suspend silently absorbs hours of lid-closed time; the numbers become untrustworthy exactly when the user was not at the keyboard.
- **Watch logind's suspend/resume signals** and pause on suspend. Needs a resident process, contradicting ADR-0002.
- **Monotonic delta.** Detects the suspend retroactively, at close time, from two clocks that only disagree when the machine slept.

## Consequences

A duration is exact, but its position in wall time is approximate: the minutes of a span that straddles a suspend are attributed to the **Focus Block**'s start day. Across a reboot the monotonic clock resets and the delta is meaningless, so a span whose `boot_id` differs from the current one cannot be closed by measurement — ADR-0008 recovers it from the last read, and `pd end --at` remains for manual correction. The frozen clock is turned into an explicit **Pause** by ADR-0006.
