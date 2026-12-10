// Package zmx manages the named sessions behind the single-terminal board.
package zmx

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/qixuan/atc/internal/config"
)

// ErrSessionNotFound indicates the target zmx session socket no longer exists.
var ErrSessionNotFound = errors.New("session not found")

func CheckInstalled() error {
	if _, err := exec.LookPath("zmx"); err != nil {
		return fmt.Errorf("zmx is required: %w (https://zmx.sh/getting-started)", err)
	}
	return nil
}

// A Unix socket path must fit sun_path, including its terminating NUL
// (104 bytes on macOS). Keep the normal location discoverable and use a
// short, private namespace for deep home or XDG paths.
func socketDir() (string, error) {
	return socketDirFor("atc-00000000")
}

func socketDirFor(sessionName string) (string, error) {
	stateDir, err := filepath.Abs(config.StateDir())
	if err != nil {
		return "", err
	}
	dir := filepath.Join(stateDir, "sockets")
	if len(filepath.Join(dir, sessionName)) < 104 {
		return dir, nil
	}
	hash := sha256.Sum256([]byte(stateDir))
	dir = fmt.Sprintf("/tmp/atc-zmx-%d-%x", os.Getuid(), hash[:12])
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return "", fmt.Errorf("expected a private socket directory owned by this user at %s", dir)
	}
	return dir, nil
}

func environment(dir string, base []string) []string {
	env := slices.DeleteFunc(base, func(s string) bool {
		k, _, _ := strings.Cut(s, "=")
		switch k {
		case "ZMX_SESSION", "ZMX_SESSION_PREFIX", "ZMX_NO_DETACH_KEY", "ZMX_DIR":
			return true
		}
		return false
	})
	return append(env, "ZMX_DIR="+dir)
}

func Start(id, sector, agent, agentCommand, cwd string, set map[string]string, unset []string) (*exec.Cmd, error) {
	dir, err := socketDir()
	if err != nil {
		return nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if agent == "agy" {
		agentCommand = agyLaunchCommand(agentCommand, exe, set)
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	// Leave failed output in its PTY until the user acknowledges it.
	// Delete the session record only on a normal exit (or after the user
	// dismisses a failure prompt), never when terminated by SIGHUP/SIGTERM
	// during shutdown or daemon teardown so resumable sessions survive reboot.
	const wrapper = `terminated=0
trap 'terminated=1' HUP TERM
"$1" -c "$2"
rc=$?
if [ "$terminated" -ne 0 ]; then
    exit "$rc"
fi
if [ "$rc" -eq 0 ]; then
    "$3" hook --session "$ATC_SESSION_ID" "$ATC_AGENT" exit >/dev/null 2>&1
else
    printf '{"exit_code":%d}\n' "$rc" | "$3" hook --session "$ATC_SESSION_ID" "$ATC_AGENT" err >/dev/null 2>&1
    printf '\n[atc] %s exited (%d) — press Enter to close\n' "$ATC_AGENT" "$rc"
    if read -r _; then
        "$3" hook --session "$ATC_SESSION_ID" "$ATC_AGENT" exit >/dev/null 2>&1
    fi
fi`
	cmd := exec.Command("zmx", "attach", "atc-"+id, "/usr/bin/env", "/bin/sh", "-c", wrapper, "atc", shell, agentCommand, exe)
	cmd.Dir = cwd
	cmd.Env = slices.DeleteFunc(os.Environ(), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return slices.Contains(unset, key)
	})
	for k, v := range set {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	path, ok := set["PATH"]
	if !ok {
		path = os.Getenv("PATH")
	}
	cmd.Env = append(cmd.Env, "ATC_SESSION_ID="+id, "ATC_SECTOR="+sector, "ATC_AGENT="+agent, "PATH="+filepath.Dir(exe)+string(os.PathListSeparator)+path)
	cmd.Env = environment(dir, cmd.Env)
	return cmd, nil
}

func Attach(id string) (*exec.Cmd, error) {
	dir, err := socketDir()
	if err != nil {
		return nil, err
	}
	// get queries just this daemon, even when another session is unresponsive.
	sockPath := filepath.Join(dir, "atc-"+id)
	if _, err = run(dir, 2*time.Second, "get", "atc-"+id); err != nil {
		if _, statErr := os.Stat(sockPath); os.IsNotExist(statErr) {
			return nil, fmt.Errorf("%w: %v", ErrSessionNotFound, err)
		}
		if isStaleSocket(sockPath) {
			_ = os.Remove(sockPath)
			return nil, fmt.Errorf("%w: %v", ErrSessionNotFound, err)
		}
		return nil, err
	}

	// zmx creates on miss. If the agent exits between get and attach, exit
	// immediately instead of starting an unrelated shell under its old ID.
	cmd := exec.Command("zmx", "attach", "atc-"+id, "/usr/bin/true")
	cmd.Env = environment(dir, os.Environ())
	return cmd, nil
}

func run(dir string, timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "zmx", args...)
	cmd.Env = environment(dir, os.Environ())
	var stderr strings.Builder
	cmd.Stderr = &stderr
	cmd.WaitDelay = 200 * time.Millisecond
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", fmt.Errorf("zmx %s: %w", args[0], ctx.Err())
	}
	if err != nil {
		return "", fmt.Errorf("zmx %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	// zmx 1.0.2 can report individual kill failures with exit status zero.
	if args[0] == "kill" && strings.Contains(stderr.String(), "failed to kill session=") {
		return "", fmt.Errorf("zmx kill: %s", strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

// List maps ATC IDs to their PTY root PIDs. Unreachable sockets retain their
// session record with a zero PID until a successful probe establishes exit.
func List() (map[string]int, error) {
	dir, err := socketDir()
	if err != nil {
		return nil, err
	}
	out, err := run(dir, 2*time.Second, "list")
	if err != nil {
		return nil, err
	}
	sessions := make(map[string]int)
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Split(strings.TrimSpace(line), "\t")
		if len(fields) < 2 || !strings.HasPrefix(fields[0], "name=") {
			return nil, fmt.Errorf("unexpected zmx list output")
		}
		id, ok := strings.CutPrefix(fields[0], "name=atc-")
		if !ok {
			continue
		}
		if slices.Contains(fields[1:], "status=cleaning up") {
			continue
		}
		pid, _ := strconv.Atoi(strings.TrimPrefix(fields[1], "pid="))
		sessions[id] = pid
	}
	return sessions, nil
}

func Kill(id string) error {
	dir, err := socketDir()
	if err != nil {
		return err
	}
	// zmx kill probes every sibling socket before killing its target. Each
	// unresponsive daemon can consume a full second of that scan.
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	timeout := 2 * time.Second
	for _, entry := range entries {
		if entry.Type()&os.ModeSocket != 0 {
			timeout += time.Second
		}
	}
	_, err = run(dir, timeout, "kill", "atc-"+id)
	if err != nil && strings.Contains(err.Error(), "SessionNotFound") {
		return nil
	}
	return err
}

// ResolveSessionIDFromPID associates sanitized hooks with their owning PTY.
func ResolveSessionIDFromPID(startPID int) string {
	sessions, err := List()
	if err != nil || len(sessions) == 0 {
		return ""
	}
	paneMap := make(map[int]string)
	for id, pid := range sessions {
		if pid > 1 {
			paneMap[pid] = id
		}
	}
	return matchAncestorPID(startPID, paneMap, parentPID)
}

func matchAncestorPID(startPID int, paneMap map[int]string, getPPID func(int) int) string {
	pid := startPID
	for hops := 0; hops < 16 && pid > 1; hops++ {
		if id, ok := paneMap[pid]; ok {
			return id
		}
		next := getPPID(pid)
		if next <= 1 || next == pid {
			break
		}
		pid = next
	}
	return ""
}

func isStaleSocket(path string) bool {
	conn, err := net.DialTimeout("unix", path, 100*time.Millisecond)
	if err == nil {
		_ = conn.Close()
		return false
	}
	return errors.Is(err, syscall.ECONNREFUSED)
}

func parentPID(pid int) int {
	cmd := exec.Command("ps", "-o", "ppid=", "-p", strconv.Itoa(pid))
	out, err := cmd.Output()
	if err != nil {
		return 0
	}
	ppid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return 0
	}
	return ppid
}
