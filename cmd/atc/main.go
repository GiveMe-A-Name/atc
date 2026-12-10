package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/qixuan/atc/internal/config"
	"github.com/qixuan/atc/internal/hooks"
	"github.com/qixuan/atc/internal/state"
	"github.com/qixuan/atc/internal/tui"
	"github.com/qixuan/atc/internal/zmx"
)

func main() {
	if len(os.Args) < 2 {
		if err := runTUI(); err != nil {
			fmt.Fprintf(os.Stderr, "atc: %v\n", err)
			os.Exit(1)
		}
		return
	}

	switch os.Args[1] {
	case "-h", "--help":
		writeUsage(os.Stdout)
	case "help":
		if err := runHelp(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "atc help: %v\n\n", err)
			writeUsage(os.Stderr)
			os.Exit(2)
		}
	case "agy-statusline": // private callback from the per-launch agy settings
		if err := runAgyStatusLine(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "atc agy-statusline: %v\n", err)
			os.Exit(1)
		}
	case "hook":
		if err := runHook(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "atc hook: %v\n", err)
			os.Exit(1)
		}
	case "setup-hooks":
		if err := runSetupHooks(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "atc setup-hooks: %v\n", err)
			os.Exit(1)
		}
	case "rename":
		if err := runRename(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "atc rename: %v\n", err)
			os.Exit(1)
		}
	case "ls":
		if err := runList(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "atc ls: %v\n", err)
			os.Exit(1)
		}
	case "config":
		if err := runConfig(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "atc config: %v\n", err)
			os.Exit(1)
		}
	case "add":
		if err := runAddSector(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "atc add: %v\n", err)
			os.Exit(1)
		}
	case "rm":
		if err := runRemoveSector(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "atc rm: %v\n", err)
			os.Exit(1)
		}
	case "proxy":
		if err := runProxy(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "atc proxy: %v\n", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", os.Args[1])
		writeUsage(os.Stderr)
		os.Exit(2)
	}
}

func runTUI() error {
	if err := zmx.CheckInstalled(); err != nil {
		return err
	}
	cfg, cfgPath, err := config.EnsureAndLoad()
	if err != nil {
		return err
	}
	store, err := state.NewStore(config.StateDir())
	if err != nil {
		return err
	}
	board := tui.New(cfg, cfgPath, store)
	defer board.Close()
	p := tea.NewProgram(board, tea.WithAltScreen())
	_, err = p.Run()
	return err
}

func runHook(args []string) error {
	fs := flag.NewFlagSet("hook", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	sessionID := fs.String("session", "", "explicit ATC session ID (defaults to $ATC_SESSION_ID)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(os.Stdout, commandHelp["hook"])
			return nil
		}
		return err
	}
	rest := fs.Args()
	if len(rest) < 2 {
		return fmt.Errorf("usage: atc hook [--session <id>] <claude|codex|agy> <event>")
	}
	store, err := state.NewStore(config.StateDir())
	if err != nil {
		return err
	}
	res, err := hooks.Handle(store, rest[0], rest[1], *sessionID, os.Stdin)
	if res.Stdout != "" {
		fmt.Println(res.Stdout)
	}
	return err
}

func runSetupHooks(args []string) error {
	fs := flag.NewFlagSet("setup-hooks", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dryRun := fs.Bool("dry-run", false, "preview changes without writing files")
	binPath := fs.String("bin", "", "path to atc binary (defaults to this executable, using its stable Homebrew link when available)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(os.Stdout, commandHelp["setup-hooks"])
			return nil
		}
		return err
	}
	reports, err := hooks.SetupAll(*binPath, *dryRun)
	if err != nil {
		return err
	}
	for _, r := range reports {
		line := fmt.Sprintf("%-8s %-14s %s", r.Target, r.Status, r.Path)
		if r.Details != "" {
			line += "  (" + r.Details + ")"
		}
		fmt.Println(line)
	}
	return nil
}

func runRename(args []string) error {
	fs := flag.NewFlagSet("rename", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	sessionID := fs.String("session", "", "explicit ATC session ID (defaults to $ATC_SESSION_ID)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(os.Stdout, commandHelp["rename"])
			return nil
		}
		return err
	}
	title := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if title == "" {
		return fmt.Errorf("usage: atc rename [--session <id>] <new-title>")
	}
	store, err := state.NewStore(config.StateDir())
	if err != nil {
		return err
	}
	return hooks.Rename(store, *sessionID, title)
}

func runList(args []string) error {
	if wantsHelp(args) {
		fmt.Fprint(os.Stdout, commandHelp["ls"])
		return nil
	}
	store, err := state.NewStore(config.StateDir())
	if err != nil {
		return err
	}
	sessions, err := store.LoadAll()
	if err != nil {
		return err
	}
	if len(sessions) > 0 {
		live, err := zmx.List()
		if err != nil {
			return err
		}
		cfg, err := config.LoadFrom(config.ConfigPath())
		if err != nil {
			cfg = config.DefaultConfig()
		}
		filtered := sessions[:0]
		for _, s := range sessions {
			if _, ok := live[s.ID]; ok {
				filtered = append(filtered, s)
				continue
			}
			if _, resumable := cfg.AgentResumeCommand(s.Agent, s.AgentSessionID); resumable {
				s.SetIdle()
				filtered = append(filtered, s)
			}
		}
		sessions = filtered
	}
	if len(sessions) == 0 {
		fmt.Println("no active ATC sessions")
		return nil
	}
	for _, s := range sessions {
		reason := ""
		if s.Reason != "" {
			reason = " (" + s.Reason + ")"
		}
		fmt.Printf("%-10s %-14s %-8s %-20s %-6s%s\n", s.ID, s.Sector, s.Agent, s.Title, s.EffectiveState(), reason)
	}
	return nil
}

func runConfig(args []string) error {
	if wantsHelp(args) {
		fmt.Fprint(os.Stdout, commandHelp["config"])
		return nil
	}
	_, path, err := config.EnsureAndLoad()
	if err != nil {
		return err
	}
	fmt.Println(path)
	return nil
}

func runAddSector(args []string) error {
	if wantsHelp(args) {
		fmt.Fprint(os.Stdout, commandHelp["add"])
		return nil
	}
	_, cfgPath, err := config.EnsureAndLoad()
	if err != nil {
		return err
	}
	dirPath := "."
	alias := ""
	if len(args) >= 1 && strings.TrimSpace(args[0]) != "" {
		dirPath = args[0]
	}
	if len(args) >= 2 {
		alias = args[1]
	}
	// Prefer the literal argument, while accepting legacy whitespace-padded CLI paths.
	if trimmed := strings.TrimSpace(dirPath); trimmed != dirPath {
		if _, err := os.Stat(config.ExpandPath(dirPath)); os.IsNotExist(err) {
			dirPath = trimmed
		}
	}
	_, sec, err := config.AddSector(cfgPath, dirPath, alias)
	if err != nil {
		return err
	}
	fmt.Printf("added sector %q -> %s\n", sec.Name, sec.Path)
	return nil
}

func runRemoveSector(args []string) error {
	if wantsHelp(args) {
		fmt.Fprint(os.Stdout, commandHelp["rm"])
		return nil
	}
	if len(args) < 1 || strings.TrimSpace(args[0]) == "" {
		return fmt.Errorf("usage: atc rm <sector-name>")
	}
	cfg, cfgPath, err := config.EnsureAndLoad()
	if err != nil {
		return err
	}
	for _, sec := range cfg.Sectors {
		if sec.Name != args[0] {
			continue
		}
		var shells zmx.WorkspaceShells
		if err := shells.CheckClosed(sec.Path); err != nil {
			return err
		}
		if _, err := config.RemoveRegisteredSector(cfgPath, sec); err != nil {
			return err
		}
		fmt.Printf("removed sector %q\n", sec.Name)
		return nil
	}
	return fmt.Errorf("sector %q not found", args[0])
}

func runProxy(args []string) error {
	if wantsHelp(args) {
		fmt.Fprint(os.Stdout, commandHelp["proxy"])
		return nil
	}
	cfg, cfgPath, err := config.EnsureAndLoad()
	if err != nil {
		return err
	}
	if len(args) == 0 {
		if cfg.Proxy != "" {
			fmt.Printf("global   %s\n", cfg.Proxy)
		} else {
			fmt.Println("global   (inherit shell)")
		}
		for _, a := range []string{"claude", "codex", "agy"} {
			if p, ok := cfg.AgentProxy[a]; ok {
				if p == "" {
					fmt.Printf("%-8s direct (unset proxy)\n", a)
				} else {
					fmt.Printf("%-8s %s\n", a, p)
				}
			} else {
				fmt.Printf("%-8s (inherit)\n", a)
			}
		}
		return nil
	}
	if len(args) < 2 {
		return fmt.Errorf("usage: atc proxy <claude|codex|agy> <url|direct|clear>")
	}
	agent, val := args[0], args[1]
	if _, err := config.SetAgentProxy(cfgPath, agent, val); err != nil {
		return err
	}
	fmt.Printf("set proxy for %s -> %s (%s)\n", agent, val, cfgPath)
	return nil
}

func runHelp(args []string) error {
	if len(args) == 0 || wantsHelp(args) {
		writeUsage(os.Stdout)
		return nil
	}
	text, ok := commandHelp[args[0]]
	if !ok {
		return fmt.Errorf("unknown command: %s", args[0])
	}
	fmt.Fprint(os.Stdout, text)
	return nil
}

func wantsHelp(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if arg == "-h" || arg == "--help" {
			return true
		}
	}
	return false
}

var commandHelp = map[string]string{
	"add": `Usage: atc add [path] [name]

Register a workspace sector in config.toml. Workspaces appear on the board
in the exact order declared in config.toml.

Arguments:
  path   Directory path to register (defaults to current directory)
  name   Optional display alias (defaults to the directory name, adding parent names on conflicts)
`,
	"rm": `Usage: atc rm <name>

Remove a workspace sector from config.toml by its configured name.
`,
	"proxy": `Usage:
  atc proxy
  atc proxy <claude|codex|agy> <url|direct|clear>

View or configure per-agent proxy settings in config.toml.
When a proxy is active, NO_PROXY automatically includes localhost, 127.0.0.1, and ::1.

Values:
  <url>    Proxy URL for the agent (e.g. http://127.0.0.1:7897)
  direct   Unset proxy environment variables for this agent
  clear    Remove per-agent override (inherit global or shell proxy)
`,
	"setup-hooks": `Usage: atc setup-hooks [--dry-run] [--bin PATH]

Install ATC lifecycle hooks non-destructively for claude, codex, and agy.
Hooks update agent state, auto-name cards from prompts, and capture reply previews.
Rerun after upgrading ATC; in Codex, open /hooks to trust newly added hooks.

Flags:
  --dry-run      Preview hook changes without writing files
  --bin string   Path to atc binary (defaults to this executable, using its stable Homebrew link when available)
`,
	"hook": `Usage: atc hook [--session ID] <claude|codex|agy> <event>

Internal hook callback invoked by agent CLIs to report activity, prompts,
replies, permissions, and errors to ATC.

Flags:
  --session string   Explicit ATC session ID (defaults to $ATC_SESSION_ID)
`,
	"rename": `Usage: atc rename [--session ID] <title>

Override the auto-generated card title for a running ATC session.

Flags:
  --session string   Explicit ATC session ID (defaults to $ATC_SESSION_ID)
`,
	"ls": `Usage: atc ls

List live zmx sessions and resumable offline ATC sessions. Each row shows
the session ID, sector, agent type, title, and effective state.
Resumable offline sessions are shown as idle.
`,
	"config": `Usage: atc config

Print the path to config.toml, creating a starter config file if it does not exist.
`,
}

func writeUsage(w io.Writer) {
	fmt.Fprint(w, `ATC — Agent Traffic Control
Attention-first TUI for supervising parallel CLI coding agents (claude, codex, agy)
in persistent zmx sessions.

Usage:
  atc                                      Launch the full-screen TUI
  atc add [path] [name]                    Register a workspace sector (defaults to current dir)
  atc rm <name>                            Remove a workspace sector
  atc proxy [agent] [url|direct|clear]     View or set per-agent proxy (claude, codex, agy)
  atc setup-hooks [--dry-run] [--bin PATH] Install hooks for claude, codex, and agy
  atc hook [--session ID] <agent> <event>  Hook callback invoked by agent CLIs
  atc rename [--session ID] <title>        Rename a running session
  atc ls                                   List live and resumable ATC sessions
  atc config                               Print config file path (creating starter if needed)
  atc help [command]                       Show help for atc or a specific command

TUI Keybindings:
  Board      ←→ / h/l switch workspace in configured order, across rows
             1-9 select a workspace by position (past the end selects the last one)
  Cards      ↑↓ / k/j select agent · Tab/Shift+Tab cycle agents
             Enter attach · Space mark ready as seen
  Actions    n new agent (1-3 choose, 4/Esc cancel) · d close agent (y confirm, n/Esc cancel)
             N find a workspace folder or enter its path · D remove empty workspace (y confirm, n/Esc cancel)
             Ctrl+/ workspace shell · q quit
  Shell      Ctrl+/ return without closing · exit or Ctrl-D to close
  Session    Ctrl+\ detach to board · Ctrl+/ workspace shell
             Ctrl+; live map (↑↓ workspace, ←→ session, Enter switch, Esc/Ctrl+; close)
             Ctrl+; requires extended terminal key reporting

Status Indicators (hook-driven; zmx tracks liveness):
  –  idle       Newly opened or inspected
  ⠋  working    Actively running a turn
  ✓  ready      New result; highlighted until seen
  !  ask        Waiting for an answer or confirmation
  ?  perm       Waiting on permission approval
  ×  err        Error or failed turn

Files & Sessions:
  Config     ~/.config/atc/config.toml ($XDG_CONFIG_HOME/atc/config.toml)
  State      ~/.local/state/atc/zmx-sessions ($XDG_STATE_HOME/atc/zmx-sessions)
  Sessions   Named atc-<id> in zmx; detaching or quitting keeps agents running.
             Long state paths store sockets in a private per-user /tmp directory.

Run "atc help <command>" or "atc <command> --help" for command-specific details.
`)
}
