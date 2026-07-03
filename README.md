# calendar-forced

An in-your-face meeting alarm for macOS. It reads your **Apple Calendar** (which
already syncs your Google/work calendars) and, for every upcoming meeting,
escalates until you *cannot* miss it — even in Focus mode, even when you're
heads-down in code.

| Stage | When | What happens |
|-------|------|--------------|
| Pre-warning | 5 min before start | Amber overlay + one alert sound. Auto-dismisses. |
| Takeover | at start | Full-screen **red** overlay + an alert sound that **repeats until you press a key**. On dismissal it opens the meeting link (Zoom/Meet/Teams/…). |

### Why it beats your current setup

- **Focus mode can't stop it.** The overlay is drawn by a native helper at the
  screen-saver window level — it's an app drawing its own window, not a
  Notification Center notification, so Focus / Do Not Disturb never suppress it.
- **You can't be too engrossed to notice.** It plays an alert sound and paints
  your whole screen. Audio reaches you even when your eyes are locked on the editor.
  (Silence it entirely with `-sound ""` if you want overlay-only.)

## Architecture

- `helper.swift` → `bin/cf-helper` — native macOS binary. `events` subcommand
  reads the calendar via EventKit; `alert` subcommand draws the overlay via AppKit.
- `main.go` → `bin/calendar-forced` — the daemon. Polls the calendar every 30s,
  tracks which meetings it has already alerted on, and drives the escalation.

No Hammerspoon, no icalBuddy, no OAuth server — just the OS.

## Build

```sh
make          # compiles both binaries into ./bin
```

Requires the Xcode command-line tools (`swiftc`) and Go — both already present.

## One-time: grant Calendar access

macOS gates calendar reads behind a privacy prompt. **Run this once from your own
Terminal** (not from a script) so the prompt can appear:

```sh
./bin/cf-helper events 120
```

Click **Allow** when macOS asks. If you dismissed it or see "denied", enable it
manually: **System Settings ▸ Privacy & Security ▸ Calendars** and turn on your
terminal (and, once installed, `cf-helper`). The helper is ad-hoc code-signed with
a stable identifier, so this grant survives rebuilds.

A successful run prints your upcoming events as JSON.

## Try the alarm right now

```sh
make test-warn      # feel the 5-minute amber warning
make test-urgent    # feel the full-screen red takeover (press any key to dismiss)
```

## Run it

Foreground (for testing):

```sh
make run
# or with options:
./bin/calendar-forced -warn 5 -poll 30 -sound Funk -skip-calendars 'Birthdays|Holidays'
```

Always-on (starts at login, restarts if it crashes):

```sh
make install        # loads a LaunchAgent
make uninstall      # removes it
tail -f calendar-forced.log
```

> The LaunchAgent runs `cf-helper` as its own process, so the first time it fires
> it may need its own Calendar grant in System Settings ▸ Privacy ▸ Calendars.

## Options

| Flag | Default | Meaning |
|------|---------|---------|
| `-warn` | `5` | Minutes before start for the pre-warning. |
| `-poll` | `30` | Calendar poll interval (seconds). |
| `-sound` | `Sosumi` | System sound name (see `/System/Library/Sounds`) or a file path; `""` disables audio. |
| `-repeat` | `4` | Seconds between repeated alert sounds at start. |
| `-skip-calendars` | — | Regex of calendar names to ignore (e.g. `Birthdays`). |
| `-helper` | auto | Path to `cf-helper`. |
| `-test-alert` | — | `warn` or `urgent` — show one alert and exit. |

## Notes / not-yet

- All-day events are ignored on purpose.
- Alert de-dup is in-memory; restarting the daemon mid-meeting could re-alert.
- Snooze and a menu-bar "next meeting" indicator are obvious next additions.
