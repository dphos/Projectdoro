# Measure work as spans inside a focus block

A **Focus Block** stores a list of **Spans**, not a `started_at`/`ended_at` pair, and its **Duration** is the sum of those spans. Paused time is therefore excluded from every total the tool reports.

## Considered Options

- **Wall-clock block** (`started_at` → `ended_at`, Duration = difference). Simpler schema, but pauses, laptop suspends and "stopped noticing" inflate the numbers the whole tool exists to report.
- **Span list.** One extra table or a JSON column, and the truth survives pause, sleep and interruption.

## Consequences

Every query must sum spans rather than subtract timestamps. Gaps between spans stay recordable, so a future report can show how fragmented a block was without changing the schema.
