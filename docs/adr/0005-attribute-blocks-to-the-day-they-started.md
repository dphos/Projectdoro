# Attribute a block to the local day it started

A **Focus Block** belongs entirely to the local calendar date of its first **Span**. Spans are never split at midnight, so a block from 23:50 to 00:30 appears as one cell on the earlier day.

## Considered Options

- **Split spans at midnight.** Every minute lands on the day it happened; a single block then occupies two grid cells and a block's total no longer equals its sum in any one row, which needs explaining every time someone reads the grid.
- **Start-day attribution.** One block, one cell, and "sum of the rows" always equals "sum of the blocks".

## Consequences

A late-night session reads as a single unit of work, which matches how it felt. Because the date is derived from the stored wall time at query time, changing the machine's timezone shifts the buckets of historical blocks; the honest fix, if it ever matters, is to snapshot the local date onto the block when it closes rather than to reinterpret old ones.
