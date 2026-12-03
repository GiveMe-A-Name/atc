# ATC — Agent Traffic Control

An attention-first, borderless TUI for supervising parallel CLI coding agents (`claude`, `codex`, `agy`) across fixed workspaces in persistent zmx sessions.

## Design Principles

- **6-State Borderless Warm Charcoal Aesthetic**:
  - `idle`: dim warm gray (`│`) — newly opened or already read
  - `working`: soft steel-blue (`▎`) + subtle spinner (`⠋`) — actively running a turn
  - `ready` (two-stage): finishes quietly with a dim green hairline (`│ ✓ agent`, no spinner, no background) during the `sweep` countdown, then batch-lifts into highlighted sage green (`▌ ✓ agent · ready` + faint green surface) when `sweep` opens; returns to `idle` once inspected
  - `confirm` (amber `▌`), `perm` (warm violet `▌`), `err` (coral red `▌`) — real-time alerts bypassing `sweep`
- **Workspace minimap**: Each workspace shows its agents in creation order. A spinner means working, `–` idle, `!` confirm, `?` permission, and `×` error. A dim `✓` lights up green at the next sweep and stays lit until the agent is inspected or resumes work. A main session that resumes replaces its checkmark with a spinner immediately, even during the countdown. The selected workspace’s cards fill the width below the map.
- **Fixed Spatial Memory**: Workspaces keep the exact order declared in `~/.config/atc/config.toml` (manage via `atc add` / `atc rm` or `N` / `X` inside the TUI); tasks never jump positions on state changes.
- **Per-Agent Proxy Isolation**: Configure independent proxies per agent via `atc proxy <claude|codex|agy> <url|direct|clear>` with automatic `NO_PROXY=localhost,127.0.0.1,::1` protection.
- **Keyboard navigation**. `Tab` and `Shift+Tab` cycle forward and backward within the focused area, wrapping at either end.
  - On the workspace map, use `h/j/k/l` or the arrow keys. Press `Enter` to select the first card in the current workspace. `j` / Down also enters the cards when there is no workspace directly below. Empty workspaces stay focused on the map.
  - In the cards, use `j/k` or Up/Down to select an agent and `Enter` to attach. Press `Space` on a completed card (`ready`) to mark it seen (`idle`) without attaching. Press `Ctrl+\` on any card, or move up from the first card, to return to its workspace.
  - Inside an agent terminal, `Ctrl+\` detaches back to that agent's card, and `Ctrl+/` opens a temporary full-screen `$SHELL` in the session's workspace (type `exit` or press `Ctrl-D` to return straight to the agent). Use `N` / `X` on the board to add or remove workspaces.
  - Inside a session, press `Ctrl+T` for a compact snapshot of the workspace map. Brackets pin your current session and `▸` follows the agent you inspect. Use `↑` / `↓` to select a workspace row and `←` / `→` to browse sessions within it. The highlighted detail shows the selected agent’s title and latest reply. Press `Enter` to attach to the selected session, or `Esc` / `Ctrl+T` to resume your current draft. Browsing preserves unread completions.
  - From the map or cards, press `Ctrl+/` to open a temporary full-screen `$SHELL` in the selected workspace. Type `exit` or press `Ctrl-D` to return.
- **Safe Agent Close**: `x` opens a confirmation dialog before stopping the agent process and removing its session. Cancel is selected by default; use `Tab` / `h` / `l` to select and `Enter` to accept, `y` to confirm directly, or `n` / `Esc` to cancel.
- **Quick Agent Spawn & Hook Auto-Naming**: Press `n` to open the centered agent picker for the selected workspace, then press `1`/`2`/`3` (`claude`/`codex`/`agy`), `4`/`Esc` to cancel, or use `Tab` / `h` / `l` + `Enter` (defaults to the last used agent); hooks update status, derive a short task title from the latest substantive prompt, and show a one-line preview of the agent's latest reply on the card's second line once finished (retained dimmed when marked `idle`, cleared on the next turn). Agent activity, permission requests and errors come from hook events. ATC polls zmx to check whether sessions still exist.

## Quick Start

Install [zmx 1.0.2](https://zmx.sh/getting-started) on your PATH. On macOS, use `brew install neurosnap/tap/zmx` or the official prebuilt binary.

ATC starts one named `atc-<id>` session per agent in the current terminal. Detaching or quitting the board leaves the agent running. Reopen ATC, select a workspace, and press `Enter` to focus its first card. Select the agent and press `Enter` again to resume. Session records and the private zmx socket directory live under `$XDG_STATE_HOME/atc/zmx-sessions` (default `~/.local/state/atc/zmx-sessions`). For state paths that exceed the Unix socket limit, ATC keeps sockets in a private, per-user directory under `/tmp` keyed by the state path. Hooks supply card titles, which you can override with `atc rename`.

```bash
go build -o atc ./cmd/atc
./atc add ~/projects/my-app             # register a workspace sector (or run `atc add` inside any repo)
./atc proxy agy http://127.0.0.1:7897   # optional per-agent proxy (use `direct` to force unset)
./atc setup-hooks --dry-run             # preview hook additions for claude, codex, agy
./atc setup-hooks                       # install hooks non-destructively
./atc                                   # launch TUI
```

> Note: After upgrading ATC, rerun `./atc setup-hooks` to register new events. Open `/hooks` inside Codex to trust the new hooks.
