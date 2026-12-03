# ATC — Agent Traffic Control

An attention-first TUI for supervising parallel CLI coding agents (`claude`, `codex`, `agy`) across fixed workspaces in persistent `zmx` sessions.

- **Session status**: Each card’s left bar shows its current status. A new result immediately gives the card a green tint; focusing it deepens the tint without marking it as seen. Press Space on the card, or attach to the session and return to the board, to mark the result as seen and show the card as idle.
- **Fixed spatial layout**: Workspaces keep their configured order; sessions persist in `zmx` when you detach or quit ATC.
- **Per-agent proxy isolation**: Route each agent through its own proxy or direct connection without affecting local servers.

## Requirements

Install [zmx](https://zmx.sh/getting-started) (`1.0.2+`) on your `PATH` (macOS: `brew install neurosnap/tap/zmx`).

## Quick Start

```bash
go build -o atc ./cmd/atc
./atc add ~/projects/my-app   # register a workspace (defaults to current dir)
./atc setup-hooks             # install hooks for claude, codex, agy (--dry-run to preview)
./atc                         # launch TUI
```

After upgrading ATC, rerun `atc setup-hooks` (and open `/hooks` in Codex to trust newly added hooks).

## Usage

Run `atc --help` for commands, TUI keybindings, status indicators, and configuration paths, or `atc help <command>` for command-specific details.
