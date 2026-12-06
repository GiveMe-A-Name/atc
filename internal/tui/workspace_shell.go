package tui

import (
	"io"
	"os/exec"

	"github.com/qixuan/atc/internal/config"
	"github.com/qixuan/atc/internal/zmx"
)

func (m Model) workspaceShell(sec config.Sector, cwd string) (*shellExec, error) {
	cmd, err := m.shells.Command(sec, cwd)
	if err != nil {
		return nil, err
	}
	return &shellExec{names: m.shells, root: sec.Path, cmd: cmd}, nil
}

type shellExec struct {
	attachIO
	names zmx.WorkspaceShells
	root  string
	cmd   *exec.Cmd
}

func (s *shellExec) Run() error {
	outcome, err := zmx.RunAttached(s.cmd, s.stdin, s.stdout, nil)
	// Native zmx detach and a real shell exit both close the client.
	if outcome != zmx.AttachToggleShell && s.names.CheckClosed(s.root) == nil {
		delete(s.names, s.root)
	}
	return err
}

// The attach proxy carries both output streams over the child's PTY.
type attachIO struct {
	stdin  io.Reader
	stdout io.Writer
}

func (e *attachIO) SetStdin(r io.Reader)  { e.stdin = r }
func (e *attachIO) SetStdout(w io.Writer) { e.stdout = w }
func (e *attachIO) SetStderr(io.Writer)   {}
