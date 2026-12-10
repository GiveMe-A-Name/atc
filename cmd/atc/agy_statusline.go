package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"

	"github.com/qixuan/atc/internal/config"
	"github.com/qixuan/atc/internal/hooks"
	"github.com/qixuan/atc/internal/state"
	"golang.org/x/sys/unix"
)

func observeAgyStatusLine(input io.Reader) {
	if id := os.Getenv("ATC_SESSION_ID"); id != "" {
		if store, err := state.NewStore(config.StateDir()); err == nil {
			_ = hooks.ObserveAgyStatus(store, id, input)
		}
	}
}

func runAgyStatusLine(args []string) error {
	switch {
	case len(args) == 0:
		observeAgyStatusLine(os.Stdin)
		_, err := io.Copy(io.Discard, os.Stdin)
		return err
	case len(args) == 1 && args[0] == "feed":
		// The observer may stop early (including on oversized input). Replay
		// its bounded prefix followed by the original, still-unread bytes.
		var prefix bytes.Buffer
		observeAgyStatusLine(io.TeeReader(os.Stdin, &prefix))
		if _, err := os.Stdout.Write([]byte{0}); err != nil {
			return err
		}
		_, err := io.Copy(os.Stdout, io.MultiReader(&prefix, os.Stdin))
		return err
	case len(args) == 2 && args[0] == "render":
		return execAgyRenderer(args[1])
	default:
		return errors.New("unexpected callback arguments")
	}
}

func execAgyRenderer(command string) error {
	// Keep agy's timeout and exit-code handling attached to the renderer's
	// own PID. A short-lived feeder observes stdin before the renderer starts,
	// then supplies exactly those bytes, without a temp file or payload argv.
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer r.Close()
	feed := exec.Command(exe, "agy-statusline", "feed")
	feed.Stdin, feed.Stdout = os.Stdin, w
	err = feed.Start()
	w.Close()
	if err != nil {
		return err
	}
	var ready [1]byte
	if _, err := io.ReadFull(r, ready[:]); err != nil {
		return err
	}
	if err := unix.Dup2(int(r.Fd()), int(os.Stdin.Fd())); err != nil {
		return err
	}
	// The original command is trusted user configuration, not status data.
	// Use the same POSIX shell as agy, including its normal ~/ expansion.
	return unix.Exec("/bin/sh", []string{"sh", "-c", command}, os.Environ())
}
