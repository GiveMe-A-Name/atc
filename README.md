# ATC — Agent Traffic Control

An attention-first, borderless TUI for supervising parallel CLI coding agents (`claude`, `codex`, `agy`) across fixed workspaces via an isolated `tmux -L atc` server.

## Design Principles

- **6-State Borderless Warm Charcoal Aesthetic**:
  - `idle`: dim warm gray (`│`) — newly opened or already read
  - `working`: soft steel-blue (`▎`) + subtle spinner (`⠋`) — actively running a turn
  - `ready`: sage green (`▎`) + faint green tint (`✓ agent · ready`) — unread completion (surfaces immediately, automatically returns to `idle` once inspected)
  - `confirm` (amber `▌`), `perm` (warm violet `▌`), `err` (coral red `▌`) — real-time alerts
  - `sweep`: quiet top-bar cadence countdown for batched review without disguising finished agents as working
- **Fixed Spatial Memory**: Workspaces keep the exact order declared in `~/.config/atc/config.toml` (manage via `atc add` / `atc rm` or `N` / `X` inside the TUI); tasks never jump positions on state changes.
- **Per-Agent Proxy Isolation**: Configure independent proxies per agent via `atc proxy <claude|codex|agy> <url|direct|clear>` with automatic `NO_PROXY=localhost,127.0.0.1,::1` protection.
- **Pure Vim Navigation**: `h/j/k/l` move, `Tab`/`Shift+Tab` switch sectors, `Enter` attaches to the native agent terminal, `Ctrl-\` detaches back to the map, `N`/`X` add/remove sectors.
- **Zero-Form Spawn & Hook Auto-Naming**: Press `n` + single key (`c`/`x`/`a`) to jump directly into the agent; hooks update status and derive a short task title from the first prompt.

## Quick Start

```bash
go build -o atc ./cmd/atc
./atc add ~/projects/my-app             # register a workspace sector (or run `atc add` inside any repo)
./atc proxy agy http://127.0.0.1:7897   # optional per-agent proxy (use `direct` to force unset)
./atc setup-hooks --dry-run             # preview hook additions for claude, codex, agy
./atc setup-hooks                       # install hooks non-destructively
./atc                                   # launch TUI
```

> Note: After installing Codex hooks, run `/hooks` once inside `codex` to trust them.
