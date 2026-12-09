# Schedule the end notification as a one-shot systemd user timer

When a **Focus Block** starts, its **Target** is scheduled with `systemd-run --user --on-active=<time left> pd notify <block-id>`; pause stops the timer, resume schedules the remainder, and end cancels it. Nothing polls, and nothing has to be running between events.

## Considered Options

- **One-shot user timer.** No resident process, fires on time even with Polybar closed, cancels cleanly.
- **Polybar tick.** Works only while Polybar is alive and the module is loaded; restarts and module reloads silently lose notifications.
- **A daemon.** Rejected by ADR-0002.

## Consequences

The timer unit id lives on the block row, so the schema has a column that exists purely for integration. Transient user timers do not survive a reboot or the end of the systemd user session, and a timer that fires late (machine suspended, or simply a slow timer) must be recognised by `pd notify` as overdue rather than reported as on time — which is why the hook re-checks the measured elapsed time and notifies only once, rather than trusting its own punctuality. Observed on this machine: a 5-second timer fired after roughly 29 seconds.
