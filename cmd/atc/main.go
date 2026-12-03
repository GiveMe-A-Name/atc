package main

import (
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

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
	case "-h", "--help", "help":
		printUsage()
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
		if err := runList(); err != nil {
			fmt.Fprintf(os.Stderr, "atc ls: %v\n", err)
			os.Exit(1)
		}
	case "config":
		if err := runConfig(); err != nil {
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
		printUsage()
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
	p := tea.NewProgram(tui.New(cfg, cfgPath, store), tea.WithAltScreen())
	_, err = p.Run()
	return err
}

func runHook(args []string) error {
	fs := flag.NewFlagSet("hook", flag.ContinueOnError)
	sessionID := fs.String("session", "", "explicit ATC session ID (defaults to $ATC_SESSION_ID)")
	if err := fs.Parse(args); err != nil {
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
	dryRun := fs.Bool("dry-run", false, "preview changes without writing files")
	binPath := fs.String("bin", "", "path to atc binary (defaults to current executable)")
	if err := fs.Parse(args); err != nil {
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
	sessionID := fs.String("session", "", "explicit ATC session ID (defaults to $ATC_SESSION_ID)")
	if err := fs.Parse(args); err != nil {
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

func runList() error {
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
		sessions = slices.DeleteFunc(sessions, func(s state.Session) bool { _, ok := live[s.ID]; return !ok })
	}
	if len(sessions) == 0 {
		fmt.Println("no active ATC sessions")
		return nil
	}
	now := time.Now()
	for _, s := range sessions {
		reason := ""
		if s.Reason != "" {
			reason = " (" + s.Reason + ")"
		}
		fmt.Printf("%-10s %-14s %-8s %-20s %-6s%s\n", s.ID, s.Sector, s.Agent, s.Title, s.EffectiveState(now), reason)
	}
	return nil
}

func runConfig() error {
	_, path, err := config.EnsureAndLoad()
	if err != nil {
		return err
	}
	fmt.Println(path)
	return nil
}

func runAddSector(args []string) error {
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
	_, sec, err := config.AddSector(cfgPath, dirPath, alias)
	if err != nil {
		return err
	}
	fmt.Printf("added sector %q -> %s\n", sec.Name, sec.Path)
	return nil
}

func runRemoveSector(args []string) error {
	if len(args) < 1 || strings.TrimSpace(args[0]) == "" {
		return fmt.Errorf("usage: atc rm <sector-name>")
	}
	_, cfgPath, err := config.EnsureAndLoad()
	if err != nil {
		return err
	}
	if _, err := config.RemoveSector(cfgPath, args[0]); err != nil {
		return err
	}
	fmt.Printf("removed sector %q\n", args[0])
	return nil
}

func runProxy(args []string) error {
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

func printUsage() {
	fmt.Print(`ATC — Agent Traffic Control

Usage:
  atc                                      Launch the full-screen TUI
  atc add [path] [name]                    Register a workspace sector (defaults to current dir)
  atc rm <name>                            Remove a workspace sector
  atc proxy [agent] [url|direct|clear]     View or set per-agent proxy (claude, codex, agy)
  atc setup-hooks [--dry-run] [--bin PATH] Install hooks for claude, codex, and agy
  atc hook [--session ID] <agent> <event>  Hook callback invoked by agent CLIs
  atc rename [--session ID] <title>        Rename a running session
  atc ls                                   List tracked sessions
  atc config                               Print config file path (creating starter if needed)
`)
}
