# Advance the cycle by reconciling on read

A **Target** is a boundary, not a suggestion: when a **Focus Block** reaches it, the block ends and the **Break** begins; when the **Break** reaches its own target, the next **Focus Block** starts on the same **Project**. So work → break → work → break, until the user stops it. Nothing auto-starts from **Idle** — the first focus block is always launched by hand.

The transition is *reconciled*, never driven by a resident clock. Any read that can observe time computes the state it should be in from measured **Duration** and applies it idempotently: if elapsed has passed the target, close the block and open the next one in the same transaction. The `systemd-run` timer stays a nudge (ADR-0003), because it fires late on this machine and does not fire at all while suspended.

The boundary is exact even though the trigger is late: the span closes at `start_mono + target`, not at the moment the transition is applied, so a timer that fires thirty seconds late does not book thirty seconds of **Overtime**.

## Considered Options

- **Notify and keep running in Overtime** (v1). The pomodoro rhythm exists only if the user ends every block by hand, so in practice the grid fills with overtime.
- **A daemon that owns the transitions.** Rejected in ADR-0002.
- **Trust the timer to fire on time.** It does not: user timers fire tens of seconds late here, and a suspended machine defers them by the whole sleep.
- **Reconcile on read.** Every consumer of state — Polybar's one-second poll, the TUI, a manual command — repairs the state before rendering it.

## Consequences

**Overtime** becomes opt-in: with `auto_advance = false` the old behaviour returns, and elapsed time past the target is counted as work. The recorded boundary is exact, but the visible transition can lag by the poll interval. Because transitions are computed from stored spans, they survive a crash between the target and the next read. The cycle continues on the same project; switching projects mid-cycle is a manual act for now.
