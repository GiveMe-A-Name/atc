package zmx

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/qixuan/atc/internal/config"
)

// WorkspaceShells caches names, never liveness. The board and any attached
// agent share one cache; a new ATC process derives the same names on demand.
type WorkspaceShells map[string]string

func (names WorkspaceShells) name(root string) (string, error) {
	if name := names[root]; name != "" {
		return name, nil
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(abs))
	// Separate from the atc-* sockets discovered as agent sessions by List.
	return fmt.Sprintf("sh-%x", sum[:10]), nil
}

// CheckClosed guards workspace removal, including after an ATC restart. No
// zmx client is needed if there has never been a shell or its socket is gone.
func (names WorkspaceShells) CheckClosed(root string) error {
	name, err := names.name(root)
	if err != nil {
		return err
	}
	dir, err := socketDirFor(name)
	if err != nil {
		return err
	}
	socket := filepath.Join(dir, name)
	if _, err := os.Lstat(socket); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if _, err := run(dir, 2*time.Second, "get", name); err != nil {
		if _, statErr := os.Lstat(socket); os.IsNotExist(statErr) || isStaleSocket(socket) {
			return nil
		}
		return err
	}
	return errors.New("exit the workspace shell before removing this workspace")
}

// Command attaches to a workspace terminal, starting $SHELL only on first use.
func (names WorkspaceShells) Command(sec config.Sector, cwd string) (*exec.Cmd, error) {
	name, err := names.name(sec.Path)
	if err != nil {
		return nil, err
	}
	dir, err := socketDirFor(name)
	if err != nil {
		return nil, err
	}
	shell := strings.TrimSpace(os.Getenv("SHELL"))
	if shell == "" {
		shell = "/bin/sh"
	}
	// A live shell may have changed directory since launch. Reattaching does
	// not require its original directory or executable to still exist.
	if _, err := os.Stat(filepath.Join(dir, name)); os.IsNotExist(err) {
		if info, err := os.Stat(cwd); err != nil {
			return nil, fmt.Errorf("workspace not found: %s", cwd)
		} else if !info.IsDir() {
			return nil, fmt.Errorf("not a directory: %s", cwd)
		}
		if _, err := exec.LookPath(shell); err != nil {
			return nil, fmt.Errorf("shell not found: %s", shell)
		}
	}
	const wrapper = `unset ZMX_NO_DETACH_KEY
CDPATH= cd -- "$3" || exit 1
printf '\033[2m[atc: %s] Ctrl+\\ to return · exit or Ctrl-D to close\033[0m\n' "$2"
exec "$1"`
	cmd := exec.Command("zmx", "attach", name, "/usr/bin/env", "/bin/sh", "-c", wrapper, "atc", shell, sec.Name, cwd)
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return key == "ATC_SECTOR" || key == "ATC_SESSION_ID" || key == "ATC_AGENT"
	})
	cmd.Env = environment(dir, append(env, "ATC_SECTOR="+sec.Name))
	names[sec.Path] = name
	return cmd, nil
}
