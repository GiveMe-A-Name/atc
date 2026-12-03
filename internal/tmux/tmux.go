package tmux

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
)

const SocketName = "atc"

type PaneStatus struct {
	SessionName string
	Dead        bool
	DeadStatus  int
	Title       string
}

func CheckInstalled() error {
	_, err := exec.LookPath("tmux")
	if err != nil {
		return fmt.Errorf("tmux not found in PATH: %w", err)
	}
	return nil
}

func SessionName(id string) string {
	return "atc-" + id
}

func socketName() string {
	if s := strings.TrimSpace(os.Getenv("ATC_TMUX_SOCKET")); s != "" {
		return s
	}
	return SocketName
}

func run(args ...string) (string, error) {
	full := append([]string{"-L", socketName()}, args...)
	cmd := exec.Command("tmux", full...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("tmux %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

// ConfigureServer applies quiet, non-intrusive styling, native-terminal parity
// options (extended-keys/CSI-u, OSC 52 + system clipboard, passthrough, smooth
// scrollback, focus/title forwarding), and a single-chord detach key on the
// isolated `atc` tmux server without touching the user's default tmux server.
func ConfigureServer(detachKey string) {
	for _, c := range serverConfigCommands(detachKey) {
		_, _ = run(c...)
	}
}

func detectCopyCommand() string {
	candidates := [][]string{
		{"pbcopy"},
		{"wl-copy"},
		{"xclip", "-selection", "clipboard"},
		{"xsel", "--clipboard", "--input"},
	}
	for _, c := range candidates {
		if _, err := exec.LookPath(c[0]); err == nil {
			return strings.Join(c, " ")
		}
	}
	return ""
}

func serverConfigCommands(detachKey string) [][]string {
	if detachKey == "" {
		detachKey = `C-\`
	}
	hint := detachKey
	if detachKey == `C-\` {
		hint = `Ctrl-\`
	}
	cmds := [][]string{
		// Terminal capabilities & truecolor (avoid wildcard cstyle/ccolour/passthrough that cause TUI flicker)
		{"set-option", "-g", "default-terminal", "tmux-256color"},
		{"set-option", "-s", "escape-time", "10"},
		{"set-option", "-s", "focus-events", "off"},
		{"set-option", "-s", "terminal-overrides[10]", "*256col*:Tc"},
		{"set-option", "-s", "terminal-features[10]", "*:extkeys:RGB:clipboard"},

		// Extended keyboard protocol (Shift+Enter / Ctrl+Enter / Alt+Enter via CSI u)
		{"set-option", "-s", "extended-keys", "on"},
		{"set-option", "-s", "extended-keys", "always"},
		{"set-option", "-s", "extended-keys-format", "csi-u"},
		{"bind-key", "-n", "S-Enter", "send-keys", "-H", "1b", "5b", "31", "33", "3b", "32", "75"},

		// Native system clipboard & deep scrollback (keep passthrough/titles/aggressive-resize off to prevent flicker)
		{"set-option", "-s", "set-clipboard", "on"},
		{"set-option", "-wg", "allow-passthrough", "off"},
		{"set-option", "-g", "history-limit", "50000"},
		{"set-option", "-wg", "aggressive-resize", "off"},
		{"set-option", "-g", "set-titles", "off"},

		// Smooth mouse wheel scrolling & intuitive Esc exit in copy-mode
		{"set-option", "-g", "mouse", "on"},
		{"bind-key", "-T", "copy-mode", "WheelUpPane", "send-keys", "-X", "-N", "3", "scroll-up"},
		{"bind-key", "-T", "copy-mode", "WheelDownPane", "send-keys", "-X", "-N", "3", "scroll-down"},
		{"bind-key", "-T", "copy-mode-vi", "WheelUpPane", "send-keys", "-X", "-N", "3", "scroll-up"},
		{"bind-key", "-T", "copy-mode-vi", "WheelDownPane", "send-keys", "-X", "-N", "3", "scroll-down"},
		{"bind-key", "-T", "copy-mode-vi", "Escape", "send-keys", "-X", "cancel"},

		// ATC lifecycle & quiet status bar
		{"set-option", "-g", "remain-on-exit", "on"},
		{"set-option", "-g", "status", "on"},
		{"set-option", "-g", "status-position", "bottom"},
		{"set-option", "-g", "status-style", "bg=#131111,fg=#6B625E"},
		{"set-option", "-g", "status-left-length", "40"},
		{"set-option", "-g", "status-left", " ATC · #{session_name} "},
		{"set-option", "-g", "status-right-length", "40"},
		{"set-option", "-g", "status-right", fmt.Sprintf(" %s return to ATC ", hint)},
		{"bind-key", "-n", detachKey, "detach-client"},
	}
	if copyCmd := detectCopyCommand(); copyCmd != "" {
		cmds = append(cmds, []string{"set-option", "-s", "copy-command", copyCmd})
	}
	return cmds
}

// Spawn creates an isolated tmux session under `-L atc` running the requested agent CLI.
// It inherits PATH, injects ATC_SESSION_ID, and applies per-agent proxy/env overrides cleanly.
func Spawn(id, sector, agent, agentCmd, cwd, detachKey string, setEnv map[string]string, unsetEnv []string) (string, error) {
	target := SessionName(id)
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/zsh"
	}

	// Ensure our own binary directory is on PATH so hooks calling `atc hook ...` always resolve.
	pathEnv := os.Getenv("PATH")
	if exe, err := os.Executable(); err == nil {
		if idx := strings.LastIndex(exe, "/"); idx > 0 {
			exeDir := exe[:idx]
			if !strings.Contains(pathEnv, exeDir) {
				pathEnv = exeDir + ":" + pathEnv
			}
		}
	}

	args := []string{
		"new-session", "-d",
		"-s", target,
		"-c", cwd,
		"-e", "PATH=" + pathEnv,
		"-e", "ATC_SESSION_ID=" + id,
		"-e", "ATC_SECTOR=" + sector,
		"-e", "ATC_AGENT=" + agent,
	}

	var keys []string
	for k := range setEnv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var inlineEnv []string
	for _, k := range keys {
		v := setEnv[k]
		args = append(args, "-e", k+"="+v)
		inlineEnv = append(inlineEnv, fmt.Sprintf("%s=%s", k, shellQuote(v)))
	}

	launchCmd := agentCmd
	if len(inlineEnv) > 0 {
		launchCmd = strings.Join(inlineEnv, " ") + " " + launchCmd
	}
	if len(unsetEnv) > 0 {
		launchCmd = "unset " + strings.Join(unsetEnv, " ") + "; " + launchCmd
	}

	// Ensure extended-keys options are configured BEFORE new-session so even the
	// very first pane inherits CSI-u Shift+Enter mode on creation.
	_, _ = run("start-server", ";", "set-option", "-s", "exit-empty", "off")
	ConfigureServer(detachKey)
	defer func() {
		_, _ = run("set-option", "-s", "exit-empty", "on")
	}()

	args = append(args, shell, "-c", launchCmd)
	if _, err := run(args...); err != nil {
		return "", err
	}
	return target, nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func AttachCmd(target, detachKey string) *exec.Cmd {
	ConfigureServer(detachKey)
	return exec.Command("tmux", "-L", socketName(), "attach-session", "-t", target)
}

func Kill(target string) error {
	_, err := run("kill-session", "-t", target)
	if err != nil && (strings.Contains(err.Error(), "can't find session") || strings.Contains(err.Error(), "no server running")) {
		return nil
	}
	return err
}

func CaptureTail(target string, lines int) (string, error) {
	if lines <= 0 {
		lines = 12
	}
	return run("capture-pane", "-t", target, "-p", "-S", fmt.Sprintf("-%d", lines))
}

// panePIDMap returns a mapping from tmux pane root PID -> ATC session ID
// (only for sessions managed under the ATC tmux server with the `atc-` prefix).
func panePIDMap() (map[int]string, error) {
	out, err := run("list-panes", "-a", "-F", "#{session_name}\t#{pane_pid}")
	if err != nil {
		if strings.Contains(err.Error(), "no server running") || strings.Contains(err.Error(), "no current client") {
			return map[int]string{}, nil
		}
		return nil, err
	}
	res := make(map[int]string)
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 2 {
			continue
		}
		if !strings.HasPrefix(parts[0], "atc-") {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(parts[1]))
		if err != nil || pid <= 0 {
			continue
		}
		res[pid] = strings.TrimPrefix(parts[0], "atc-")
	}
	return res, nil
}

// ResolveSessionIDFromPID walks up the Unix parent PID tree from startPID
// until it matches a pane PID inside the isolated `atc` tmux server.
// This reliably identifies the owning ATC session even when an agent CLI
// (such as Codex) sanitizes/strips custom environment variables from hooks.
func ResolveSessionIDFromPID(startPID int) string {
	paneMap, err := panePIDMap()
	if err != nil || len(paneMap) == 0 {
		return ""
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

func ListPanes() (map[string]PaneStatus, error) {
	out, err := run("list-panes", "-a", "-F", "#{session_name}\t#{pane_dead}\t#{pane_dead_status}\t#{pane_title}")
	if err != nil {
		if strings.Contains(err.Error(), "no server running") || strings.Contains(err.Error(), "no current client") {
			return map[string]PaneStatus{}, nil
		}
		return nil, err
	}
	res := make(map[string]PaneStatus)
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 4)
		if len(parts) < 2 {
			continue
		}
		dead := parts[1] == "1"
		status := 0
		if len(parts) >= 3 && parts[2] != "" {
			status, _ = strconv.Atoi(parts[2])
		}
		title := ""
		if len(parts) >= 4 {
			title = strings.TrimSpace(parts[3])
		}
		res[parts[0]] = PaneStatus{
			SessionName: parts[0],
			Dead:        dead,
			DeadStatus:  status,
			Title:       title,
		}
	}
	return res, nil
}
