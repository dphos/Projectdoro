# Projectdoro — Specification (v1)

Measures work time per **Project** using the pomodoro rhythm, from the terminal, with a Polybar module as the always-visible control surface. Vocabulary is defined in [GLOSSARY.md](./GLOSSARY.md); the decisions and their rejected alternatives live in [docs/adr/](./docs/adr/).

## 1. Scope

**In scope**

- Start / pause / resume / end a **Focus Block** on a **Project**, from CLI and Polybar.
- **Break** records that are measured but never attributed to a Project.
- Configurable **Target** per block (default 25 min) and break target (default 5 min).
- Desktop notification at block start, at Target, and at break Target.
- A grid report of Duration per Project per day, drawn as a TUI.
- A Polybar label that refreshes every second and accepts mouse clicks.

**Out of scope, deliberately**

No manual time entry. No editing or deleting history. No multiple concurrent blocks. No per-project Targets. No mobile app or sync protocol — only a schema that will not need rewriting when one arrives. No TUI controls in v1: the grid is a viewer, Polybar is the control surface.

## 2. Domain model

| Concept | Rule |
| --- | --- |
| **Project** | Stable `id`, a display name, archived flag. Created on first use. Renaming never changes the `id`. |
| **Focus Block** | Belongs to exactly one Project. Has a Target, a status (`running` / `paused` / `ended`), and one or more Spans. |
| **Break** | Same lifecycle as a Focus Block but belongs to no Project and never fires a "focus complete" notification. |
| **Span** | A contiguous measured interval. Duration is monotonic, never wall-clock (ADR-0004). |
| **Duration** | Sum of a block's Span durations. Paused time and suspended time are excluded. |

**Invariants**

1. At most one block is `running` or `paused` at any moment, across both kinds.
2. A Span is open only while its block is `running`.
3. Every reported total is the sum of Span durations. Nothing is derived from wall-clock subtraction.
4. Nothing is ever invented: when a value cannot be measured, the CLI asks for it (`pd end --at`) instead of estimating.

## 3. Persistence

SQLite, WAL mode, `busy_timeout = 5000`, `foreign_keys = ON`, schema version in `PRAGMA user_version`.

```sql
CREATE TABLE projects (
  id          TEXT PRIMARY KEY,          -- UUIDv7
  name        TEXT NOT NULL,
  name_norm   TEXT NOT NULL UNIQUE,      -- lower(name), trimmed; the lookup key
  created_at  INTEGER NOT NULL,          -- epoch ms, UTC
  updated_at  INTEGER NOT NULL,
  archived_at INTEGER,
  deleted_at  INTEGER
);

CREATE TABLE blocks (
  id          TEXT PRIMARY KEY,
  project_id  TEXT REFERENCES projects(id),  -- NULL for breaks
  kind        TEXT NOT NULL CHECK (kind IN ('focus','break')),
  target_ms   INTEGER NOT NULL DEFAULT 0,    -- 0 = no target, never notifies
  status      TEXT NOT NULL CHECK (status IN ('running','paused','ended')),
  started_at  INTEGER NOT NULL,              -- epoch ms UTC, first span start
  ended_at    INTEGER,
  timer_unit  TEXT,                          -- systemd unit id, NULL when no timer
  notified_at INTEGER,                       -- set once the target notification fired
  updated_at  INTEGER NOT NULL,
  deleted_at  INTEGER,
  CHECK (kind = 'break' OR project_id IS NOT NULL)
);

CREATE TABLE spans (
  id         TEXT PRIMARY KEY,
  block_id   TEXT NOT NULL REFERENCES blocks(id),
  start_wall INTEGER NOT NULL,   -- epoch ms UTC
  start_mono INTEGER NOT NULL,   -- CLOCK_MONOTONIC ns
  boot_id    TEXT NOT NULL,
  end_wall   INTEGER,
  end_mono   INTEGER,
  updated_at INTEGER NOT NULL
);

CREATE INDEX idx_spans_block ON spans(block_id);
CREATE INDEX idx_blocks_status ON blocks(status) WHERE deleted_at IS NULL;
```

Rules:

- IDs are UUIDv7 text. Timestamps are epoch milliseconds UTC.
- Deletion is soft (`deleted_at`) so a future peer device cannot resurrect a row. `pd discard` is the only deletion path and sets the flag.
- The at-most-one-active-block invariant is enforced in a transaction; a partial unique index is not enough because two kinds share the constraint. Re-check inside the write transaction.

## 4. Time measurement

Span duration = `end_mono - start_mono`.

- While a span is open, the elapsed portion is computed against the current boot's monotonic clock, which stops while the machine sleeps. Closing a lid therefore pauses measurement with no process involved.
- If `span.boot_id != current boot_id`, the machine rebooted between start and close: the monotonic delta is meaningless. `pd end` refuses without `--at`, and `pd end --at HH:MM` accepts a user-supplied end time. `pd discard` always works.
- Placement in wall time comes from `start_wall` only. Day attribution uses the local date of the block's first span (ADR-0005).

## 5. CLI

Binary `pd`. Global flags: `--db`, `--config`, `--json` where applicable.

| Command | Behaviour |
| --- | --- |
| `pd start -p <project> [-t <min>]` | Creates the project if unknown. Refuses if any block is active. Refuses if the project is archived. Opens a span, sets `running`, schedules the Target timer, notifies start. |
| `pd pause` | Closes the open span, `paused`, cancels the timer. Refuses if nothing is running. |
| `pd resume` | Opens a new span, `running`, reschedules the timer for the remaining time to Target. |
| `pd toggle` | `pause` if running, `resume` if paused. The Polybar left-click target. |
| `pd end [--at <HH:MM\|ISO8601>]` | Closes the open span, `ended`, cancels the timer. `--at` required only when `boot_id` changed. |
| `pd discard` | Soft-deletes the active block, cancels the timer. |
| `pd break [-t <min>]` | Starts a Break. Refuses while a Focus Block is active. |
| `pd start --pick` | Lists non-archived projects through the configured picker (`rofi -dmenu` by default), offering "new project…". |
| `pd status [--label]` | Human summary; `--label` is the single line Polybar renders. |
| `pd report [--days N]` | Plain-text grid for pipes and SSH. Default 14 days. |
| `pd tui` | The grid, styled. v1 is read-only. |
| `pd project ls\|rename <old> <new>\|archive <name>\|unarchive <name>` | Project administration. |
| `pd config` | Prints the resolved config and paths — the "why is my Target 45" command. |
| `pd notify <block-id>` | Internal. Invoked by the systemd timer, never by hand. |

Output conventions: `h:mm` for durations, `hh:mm:ss` while a block runs. Exit `0` success, `1` refusal (no active block, already running, unknown project, unmeasurable span), `2` usage error.

`pd status --label` renders from `config.toml` icons:

```
idle      🍅
running   ▶ 12:34/25:00 api
paused    ⏸ 12:34/25:00 api
overtime  ⏰ 32:10/25:00 api
break     ☕ 03:12/05:00
```

## 6. Notifications

Scheduled by a transient systemd user timer at block start (ADR-0003):

```
systemd-run --user --collect --unit=projectdoro-<block-id> \
  --on-active=<time remaining> pd [--db <path> --config <path>] notify <block-id>
```

The timer repeats the global `--db` and `--config` flags so the notify hook opens the same database and configuration that started the block.

`pd notify` is idempotent and self-correcting: if the block is no longer active it does nothing; if the Target has not actually been reached it reschedules for the remainder; if it has, it notifies once.

Events, all enabled by default except pause/resume:

| Event | Title | Body |
| --- | --- | --- |
| start | `Focus block started` | `api · 25m` |
| target | `Focus block complete` | `api · 25m` |
| break target | `Break over` | `5m` |
| pause / resume | off by default | — |

Delivery is `notify-send -a Projectdoro` unless `notify.command` is set, in which case it is executed with `title` and `body` as arguments — that is how you add sound without changing the binary.

## 7. Polybar

```ini
[module/projectdoro]
type = custom/script
exec = pd status --label
interval = 1
click-left = pd toggle
click-right = pd end
click-middle = pd start --pick
```

`interval` rather than `tail` because nothing pushes events (ADR-0002). Ship this block as documentation; never edit the user's Polybar config.

## 8. Grid

Rows are Projects, columns are the last N local dates ending today, cells are Durations, with a `break` row and a per-project total column.

```
project            25  26  27  28  29  30  01  02  03  04  05  06  07  08  total
api              1:30   .   . 2:00   .   .   .   .   .   .   .   . 0:45 2:15  6:30
projectdoro         .   . 0:50   .   . 0:20   . 1:20   .   .   .   .   . 1:00  3:30
api (archived)      . 1:10   .   .   .   .   .   .   .   .   .   .   .   .  1:10
break            0:05   .   . 0:05   .   .   .   .   .   .   .   .   . 0:10  0:20
```

- Zero renders as `.`; durations as `h:mm`.
- No colour carries meaning. Archived projects keep their history and are labelled.
- `--days N` widens the window. `--json` emits `{project, kind, date, minutes}` rows.

## 9. TUI (v1)

Bubbletea + lipgloss, invoked as `pd tui`, read-only.

```
▶ api  12:34/25:00          today 3:20   break 0:20   ← header
[grid]
←/→ window by one day   q quit   r refresh
```

Header shows the active block exactly as `--label` does. The window defaults to 14 days and shifts without leaving the process. No key starts, stops or edits anything.

## 10. Configuration

`$XDG_CONFIG_HOME/projectdoro/config.toml`, data at `$XDG_DATA_HOME/projectdoro/projectdoro.db`. Precedence: flag > `PD_*` environment variable > config file > built-in default. Environment support exists for one-off overrides; it is not a configuration mechanism, because Polybar, your shell and systemd user units each have a different environment.

```toml
target          = 25      # minutes, 0 disables notifications
break_target    = 5
grid_days       = 14
db_path         = ""      # empty = XDG default
picker          = "rofi -dmenu -p project"

[notify]
enabled = true
events  = ["start", "target"]   # add "pause", "resume"
command = ""                    # empty = notify-send

[icons]
idle    = "🍅"
running = "▶"
paused  = "⏸"
overtime = "⏰"
break   = "☕"
```

## 11. Failure cases

| Situation | Behaviour |
| --- | --- |
| `pd start` while a block is active | Print the active block and refuse. Never auto-close. |
| Lid closed for 16 h, then `pd end` | Duration is measured correctly; the suspended hours were never counted. |
| Rebooted mid-block, then `pd end` | Refuse, demand `--at`, offer `pd discard`. |
| `pd break` while a Focus Block runs | Refuse, print `pd end` then `pd break`. |
| Target timer fires late | `pd notify` checks real elapsed time; notifies once if due, reschedules if not. |
| Two `pd` processes at once | SQLite write transaction with `busy_timeout`; the invariant check runs inside it. |
| Archived project named in `pd start` | Refuse, suggest `unarchive`. |

## 12. Delivery

Go module, single static binary, `modernc.org/sqlite` (no cgo), `google/uuid` (v7), `charmbracelet/bubbletea` + `lipgloss` for the TUI. Layout: `cmd/pd`, `internal/store`, `internal/clock` (injectable wall + monotonic + boot id), `internal/notify`, `internal/report`, `internal/tui`.

Testing: `internal/clock` is fakeable so pause/resume/suspend/reboot are all table tests; duration math and grid formatting get golden tests; no test shells out to `systemd-run` or `notify-send` — those sit behind an interface.

## 13. Deferred to v2

Sync protocol and mobile client; TUI controls; editing history; per-project targets; weekly rollups; pomodoro presets.

## 14. Runtime findings

Verified on 2026-12-08:

- **Notification timers work end to end** — a block with a 1-minute Target produced its completion notification through `systemd-run --user` → `pd notify` → configured command.
- **User timers on this machine fire late, tens of seconds late** (a 5-second timer fired after ~29 seconds). At a 25-minute Target this is noise, and it is exactly why `pd notify` checks real elapsed time instead of assuming the timer was punctual.
- **Still unverified:** that `CLOCK_MONOTONIC` excludes suspend on this specific laptop. Test with a short block, close the lid for two minutes, reopen, and run `pd status` — the elapsed time must not jump.
