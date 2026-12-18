package main_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIHelp(t *testing.T) {
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "atc")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}

	cfgHome := filepath.Join(tmp, "config")
	stateHome := filepath.Join(tmp, "state")
	run := func(args ...string) (string, string, error) {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env = append(os.Environ(),
			"XDG_CONFIG_HOME="+cfgHome,
			"XDG_STATE_HOME="+stateHome,
		)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		return stdout.String(), stderr.String(), err
	}

	for _, args := range [][]string{{"--help"}, {"-h"}, {"help"}} {
		stdout, stderr, err := run(args...)
		if err != nil {
			t.Fatalf("atc %v failed: %v (stderr: %s)", args, err, stderr)
		}
		if stderr != "" {
			t.Fatalf("atc %v wrote to stderr: %s", args, stderr)
		}
		for _, want := range []string{
			"Usage:",
			"TUI Keybindings:",
			"←→ / h/l switch workspace",
			"1-9 select a workspace by position",
			"d close agent",
			"D remove empty workspace",
			"Ctrl+; live map",
			`Ctrl+\ workspace shell`,
			"Ctrl+/ detach to board",
			"Status Indicators",
			"New result; highlighted until seen",
			"Files & Sessions:",
			"zmx-sessions",
			"atc help <command>",
		} {
			if !strings.Contains(stdout, want) {
				t.Errorf("atc %v stdout missing %q:\n%s", args, want, stdout)
			}
		}
	}

	subcommands := map[string]string{
		"add":         "Usage: atc add [path] [name]",
		"rm":          "Usage: atc rm <name>",
		"proxy":       "NO_PROXY",
		"setup-hooks": "--dry-run",
		"hook":        "--session",
		"rename":      "--session",
		"ls":          "Usage: atc ls",
		"config":      "Usage: atc config",
	}
	for cmdName, want := range subcommands {
		for _, args := range [][]string{{"help", cmdName}, {cmdName, "--help"}, {cmdName, "-h"}} {
			stdout, stderr, err := run(args...)
			if err != nil {
				t.Fatalf("atc %v failed: %v (stderr: %s)", args, err, stderr)
			}
			if stderr != "" {
				t.Fatalf("atc %v wrote to stderr: %s", args, stderr)
			}
			if !strings.Contains(stdout, want) {
				t.Errorf("atc %v stdout missing %q:\n%s", args, want, stdout)
			}
		}
	}

	// Running help must not create config or state directories as a side effect.
	if _, err := os.Stat(cfgHome); !os.IsNotExist(err) {
		t.Errorf("help created config dir %s", cfgHome)
	}
	if _, err := os.Stat(stateHome); !os.IsNotExist(err) {
		t.Errorf("help created state dir %s", stateHome)
	}

	stdout, stderr, err := run("help", "nonexistent")
	if err == nil {
		t.Fatalf("expected error for unknown help topic, got stdout:\n%s", stdout)
	}
	if stdout != "" {
		t.Errorf("expected empty stdout on unknown help topic, got:\n%s", stdout)
	}
	if !strings.Contains(stderr, "unknown command: nonexistent") || !strings.Contains(stderr, "Usage:") {
		t.Errorf("unexpected stderr for unknown help topic:\n%s", stderr)
	}
}
