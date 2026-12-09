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

**Target**:
The length of a **Focus Block** at which its end notification fires. Work may continue past it as **Overtime**.
_Avoid_: Goal, limit, pomodoro length

**Overtime**:
Work measured in a **Focus Block** beyond its **Target**.
_Avoid_: Overflow, extra
