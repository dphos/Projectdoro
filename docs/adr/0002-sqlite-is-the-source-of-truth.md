# SQLite is the single source of truth; no daemon owns the clock

The database is the only state. A block's running/paused state is a row, elapsed time is computed from stored **Spans**, and both the CLI and the Polybar module are ordinary readers and writers of the same rows.

## Considered Options

- **Long-lived daemon** holding the running block in memory, with clients talking to it over a socket. Gives live events, costs a second source of truth, dies on reboot and crashes, and needs supervision.
- **Database as state.** One file, readable by any process, survives reboots and crashes by construction.

## Consequences

Nothing ticks, so nothing can fire a notification on its own: the end-of-**Target** notification has to be scheduled outside the process (see ADR-0003). Polybar must poll instead of receiving pushes, which also means Polybar's refresh rate bounds how fresh the displayed time is.
