# ATC — Agent Traffic Control

An attention-first, borderless TUI for supervising parallel CLI coding agents (`claude`, `codex`, `agy`) across fixed workspaces in persistent zmx sessions.

## Design Principles

- **6-State Borderless Warm Charcoal Aesthetic**:
  - `idle`: dim warm gray (`│`) — newly opened or already read
  - `working`: soft steel-blue (`▎`) + subtle spinner (`⠋`) — actively running a turn
  - `ready` (two-stage): finishes quietly with a dim green hairline (`│ ✓ agent`, no spinner, no background) during the `sweep` countdown, then batch-lifts into highlighted sage green (`▌ ✓ agent · ready` + faint green surface) when `sweep` opens; returns to `idle` once inspected
  - `confirm` (amber `▌`), `perm` (warm violet `▌`), `err` (coral red `▌`) — real-time alerts bypassing `sweep`
- **Fixed Spatial Memory**: Workspaces keep the exact order declared in `~/.config/atc/config.toml` (manage via `atc add` / `atc rm` or `N` / `X` inside the TUI); tasks never jump positions on state changes.
- **Per-Agent Proxy Isolation**: Configure independent proxies per agent via `atc proxy <claude|codex|agy> <url|direct|clear>` with automatic `NO_PROXY=localhost,127.0.0.1,::1` protection.
- **Pure Vim Navigation**: `h/j/k/l` move, `Tab`/`Shift+Tab` switch sectors, `Enter` attaches to the native agent terminal, `Ctrl-\` detaches back to the map, `N`/`X` add/remove sectors.
- **Safe Agent Close**: `x` opens a confirmation dialog before stopping the agent process and removing its session. Cancel is selected by default; use `Tab` / `h` / `l` to select and `Enter` to accept, `y` to confirm directly, or `n` / `Esc` to cancel.
- **Zero-Form Spawn & Hook Auto-Naming**: Press `n` + single key (`c`/`x`/`a`) to jump directly into the agent; hooks update status and derive a short task title from the first prompt.

## Quick Start

Install [zmx 1.0.2](https://zmx.sh/getting-started) on your PATH. On macOS, use `brew install neurosnap/tap/zmx` or the official prebuilt binary.

ATC starts one named `atc-<id>` session per agent in the current terminal. Detaching or quitting the board leaves the agent running. Reopen ATC and press Enter to resume. Session records and the private zmx socket directory live under `$XDG_STATE_HOME/atc/zmx-sessions` (default `~/.local/state/atc/zmx-sessions`). For state paths that exceed the Unix socket limit, ATC keeps sockets in a private, per-user directory under `/tmp` keyed by the state path. Hooks supply card titles, which you can override with `atc rename`.

```bash
go build -o atc ./cmd/atc
./atc add ~/projects/my-app             # register a workspace sector (or run `atc add` inside any repo)
./atc proxy agy http://127.0.0.1:7897   # optional per-agent proxy (use `direct` to force unset)
./atc setup-hooks --dry-run             # preview hook additions for claude, codex, agy
./atc setup-hooks                       # install hooks non-destructively
./atc                                   # launch TUI
```

> Note: After installing Codex hooks, run `/hooks` once inside `codex` to trust them.
