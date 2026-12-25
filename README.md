# ATC — Agent Traffic Control

An attention-first TUI for supervising parallel CLI coding agents (`claude`, `codex`, `agy`) across fixed workspaces in persistent `zmx` sessions.

- **Session status**: In truecolor and 256-color terminals, each card’s background shows its status: gray for idle, blue for working, green for an unread result, amber for a question, violet for a permission request, and red for an error. Focus strengthens the tint without changing the status. To mark a result as seen and return the card to gray, press Space on it or return to the board after visiting the session.
- **Card focus**: Terminals that confirm both Kitty graphics and key release reporting blur the titles and details of unselected idle and working cards. Press lowercase `f` to show all cards. Press it again to restore blur. This choice lasts across workspaces until you quit ATC. The map, selected card, unread results, questions, permission requests, and errors stay clear. Other terminals keep the full text. This is a visual aid, not a privacy feature.
- Each card follows the main conversation in a terminal started or resumed by ATC. In Codex, the first message after `/new` switches the existing card and its resume target. Recaps, automatic titles, and subagent approvals leave the card alone.
- **Claude Code interruptions**: Pressing Esc to end a turn returns the card to idle without an unread result. This uses the [Interrupt hook](https://code.claude.com/docs/en/hooks#interrupt) in Claude Code 2.1.335 and later. Run `atc setup-hooks` after upgrading ATC.
- **agy interruptions**: If Esc ends a turn without a `Stop` hook, ATC uses agy’s official status line to return a working card to idle without a reply notification. Background tasks and running subagents keep it working; a normal completion still shows an unread result. This uses a launch-only settings override (tested with agy 1.5.27); reattaching to an existing agy process does not install it. Custom shell wrappers and commands with their own `--settings` keep their existing behavior.
- **Question previews**: When Claude Code or Codex opens a question prompt, the session card shows `ask` and a preview of the question. Open the session to answer. Tool approvals still show `permission`.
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

On the board, press `N` to search folders under `~/`. Select a match with the arrow keys and press Enter to add it. Paste an absolute or `~/` path to select a folder directly, including hidden or ignored directories. Both the board and `atc add` use the directory name, adding parent names on conflicts (for example, `api` and `personal/api`).

After upgrading ATC, rerun `atc setup-hooks` (and open `/hooks` in Codex to trust newly added hooks).

## Usage

Run `atc --help` for commands, TUI keybindings, status indicators, and configuration paths, or `atc help <command>` for command-specific details.

Selecting a workspace on the board focuses its first unread result (`ready`). If none is ready, focus goes to the first question or permission request (equal priority), then an error, a working session, or an idle session. Cards stay in list order. Selection alone does not mark a result as seen, and status updates do not move your cursor.

Press `Ctrl+/` in an agent session to return to the board. Press `Ctrl+\` from the board or an agent to open that workspace’s shell. Press `Ctrl+\` again to return to where you came from without stopping your commands. This shortcut takes over the terminal’s usual SIGQUIT key. In the shell, `Ctrl+/` goes to the foreground program. Even after quitting and reopening ATC, `Ctrl+\` reconnects to the same shell. Use `exit` or Ctrl+D at an empty prompt to end it; next time you’ll get a fresh shell.

In an attached agent session, press `Ctrl+;` to open the live session map. Use the arrows to inspect workspaces and sessions, Enter to switch, or Esc or `Ctrl+;` to return to the current session. The shortcut requires a terminal that reports `Ctrl+;` separately from a plain semicolon (Kitty CSI u or xterm modifyOtherKeys). In Ghostty, `keybind = ctrl+semicolon=csi:59;5u` can explicitly send that event in any keyboard mode.
