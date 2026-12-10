# Projectdoro

Measures work time against **Projects** using a pomodoro rhythm, where every measured unit of work is a **Focus Block** with a configurable **Target**.

## Language

**Project**:
A named, persistently identified thing that time can be attributed to.
_Avoid_: Category, tag, task

**Focus Block**:
One unit of work on a single **Project**, run toward a configurable **Target**.
_Avoid_: Session, pomodoro, timer run

**Span**:
A contiguous stretch of measured work inside a **Focus Block**.
_Avoid_: Interval, period

**Duration**:
The sum of a **Focus Block**'s **Spans**. Paused time is never part of it.
_Avoid_: Elapsed, total time

**Pause**:
A state of a **Focus Block** in which no **Span** accrues.
_Avoid_: Break, stop

**Break**:
Non-work time owned by no **Project** and counted in no **Duration**.
_Avoid_: Rest, pause

**Cycle**:
The chain of **Focus Blocks** and **Breaks** that advances by itself toward each block's **Target**, on the same **Project**, until the user stops it. Nothing auto-starts from **Idle**.
_Avoid_: Run, sequence

**Target**:
The length of a **Focus Block** at which the **Cycle** advances to the next block. Reaching it ends the block; time past it is only measured as **Overtime** when auto-advance is off.
_Avoid_: Goal, limit, pomodoro length

**Overtime**:
Work measured in a **Focus Block** beyond its **Target**. Only possible when auto-advance is off.
_Avoid_: Overflow, extra

**Suspend**:
A machine sleep during which the monotonic clock stops but boot time keeps advancing. A block that was running comes back **Paused**, at the moment it slept.
_Avoid_: Sleep, lid

**Last Seen**:
The most recent moment a read observed an open **Span**. It bounds the recovery of a block orphaned by a shutdown.
_Avoid_: Heartbeat, checkpoint
