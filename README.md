# Projectdoro

A pomodoro timer that records time per project, shows where the week went, and
lives in your Polybar. Configurable targets, no daemon, no manual time entry.

- `pd start -p api -t 45` — start a focus block on `api` with a 45-minute target
- `pd tui` — the grid: projects × days, break time included
- Polybar label with pause/resume/end on click
- Closing the lid stops the clock; the notification arrives anyway

The full behaviour is in [SPEC.md](./SPEC.md); the vocabulary is in
[GLOSSARY.md](./GLOSSARY.md); the *why* behind the odd-looking choices is in
[docs/adr/](./docs/adr/).

## Build

```sh
go build -o bin/pd ./cmd/pd
# or
go install ./cmd/pd
```

Requires Go 1.24+, Linux (uses `CLOCK_MONOTONIC` and `systemd-run --user`).

## Use

```sh
pd start -p api            # 25 minutes by default
pd start -p api -t 45     # just this block
pd start -p api -t 0      # no target, no notification
pd pause / pd resume      # or: pd toggle
pd end                    # or: pd end --at 17:45
pd break                  # after the block ends
pd status                 # or: pd status --label for Polybar
pd report --days 14
pd tui
```

Projects are created on first use. `pd project ls | rename | archive | unarchive`
administers them; archiving keeps the history visible and stale projects out of
the picker.

## Polybar

```ini
[module/projectdoro]
type = custom/script
exec = pd status --label
interval = 1
click-left = pd toggle
click-right = pd end
click-middle = pd start --pick
```

`pd start --pick` lists projects in `rofi -dmenu`; typing a name that does not
exist yet creates it.

## Configuration

`~/.config/projectdoro/config.toml`, data in
`~/.local/share/projectdoro/projectdoro.db`. Flags beat `PD_*` environment
variables, which beat the file. Check what is in effect with `pd config`.

```toml
target       = 25
break_target = 5
auto_advance = true                     # false = notify and run in overtime
grid_days    = 14
db_path      = ""                       # empty = XDG default
picker       = "rofi -dmenu -p project"

[notify]
enabled = true
events  = ["start", "target", "suspend", "recover"]   # add "pause", "resume"
command = ""                            # empty = notify-send; gets title and body as arguments

[icons]
idle     = "\uf017"   # clock, followed by today's total
running  = "\uf04b"
paused   = "\uf04c"
overtime = "\uf253"
break    = "\uf0f4"
```

## Behaviour worth knowing

- **Paused time is not work.** Duration is the sum of measured spans.
- **A closed lid is not work.** Spans are measured on the monotonic clock, which
  does not advance during suspend.
- **A reboot is not work.** A block orphaned by an unclean shutdown is closed at
  the last heartbeat a read left behind; `pd end --at HH:MM` can correct it.
- **Nothing is backfilled.** There is no manual entry: the grid is what was
  actually measured.
- **One block at a time.** Starting a second one is refused, not silently
  resolved.
