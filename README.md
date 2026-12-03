# ATC — Agent Traffic Control

An attention-first TUI for supervising parallel CLI coding agents (`claude`, `codex`, `agy`) across fixed workspaces in persistent `zmx` sessions.

- **Session status**: In truecolor and 256-color terminals, each card’s background shows its status: gray for idle, blue for working, green for an unread result, amber for a question, violet for a permission request, and red for an error. Focus strengthens the tint without changing the status. To mark a result as seen and return the card to gray, press Space on it or return to the board after visiting the session.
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

## Packaging for Apple Silicon

On the build machine, run `sh scripts/package-macos-arm64.sh 0.1.0` (replace the version for each release). This only prepares local files under `dist/v0.1.0/`: a macOS ARM64 archive, `SHA256SUMS`, and `Formula/atc.rb`. It does not create a tag, publish anything, or install hooks.

For a Homebrew release, attach the archive to the matching `v0.1.0` GitHub Release and put the generated formula in your `homebrew-tap` repository. The formula installs the prebuilt executable and depends on `zmx`, not Go. Once published, run `brew install neurosnap/tap/zmx giveme-a-name/tap/atc` on the other Apple Silicon Mac, then `atc setup-hooks`. No `--bin` is needed for a linked Homebrew installation.

## Usage

Run `atc --help` for commands, TUI keybindings, status indicators, and configuration paths, or `atc help <command>` for command-specific details.
