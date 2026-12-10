# Recover orphaned blocks with a read heartbeat

A span whose `boot_id` differs from the current one cannot be closed by measurement (ADR-0004). After an unclean shutdown the **Focus Block** therefore stays open forever: the label shows `??:??`, and `pd start` refuses because a block is already active. The tool has to be repaired by hand with `pd end --at`.

Reads now leave a heartbeat. Any read that already touches the database — in practice Polybar's one-second `pd status` — refreshes `last_seen` on the open span, throttled to at most once every thirty seconds so the write rate stays negligible. On the first read after a reboot — there is no startup event without a daemon — if the active block's span belongs to a different boot, the block is closed at `last_seen` and marked as recovered rather than left dangling. Mutating commands that act on a block recover first, so a start does not collide with an orphan; `end` keeps its explicit `--at` path instead of guessing.

## Considered Options

- **Close at the span's own start.** Loses the entire session; the timestamp is the only one we have if we never heartbeat.
- **Keep refusing and ask for `pd end --at`** (v1). Correct but leaves the tool stuck until the user notices, which they often will not.
- **A daemon heartbeat.** Rejected in ADR-0002.
- **Heartbeat from reads.** The poll that Polybar already runs pays for it, and the write is one row update per thirty seconds.

## Consequences

At most thirty seconds of work is lost to a shutdown, and only the last interval before it. A read is no longer strictly read-only, which matters for any future read-only replica or export path. `pd end --at` remains available for correcting a wrong recovery.
