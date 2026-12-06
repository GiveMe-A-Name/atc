package main_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/qixuan/atc/internal/config"
	"github.com/qixuan/atc/internal/state"
)

func TestSessionMinimapAcknowledgesOnlyAttachedReplies(t *testing.T) {
	if _, err := exec.LookPath("zmx"); err != nil {
		t.Skip("requires zmx")
	}
	root, err := os.MkdirTemp("/tmp", "atc-map-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	t.Setenv("XDG_STATE_HOME", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("SHELL", "/bin/sh")
	cleanTestZmx(t, root)
	cfg := config.Config{
		Agents:  map[string]string{"claude": `echo "$ATC_SESSION_ID" > "$ATC_SECTOR.id"; echo "attached-$ATC_SECTOR"; exec cat`},
		Sectors: []config.Sector{{Name: "sibling", Path: root}, {Name: "current", Path: root}},
	}
	if err := config.Save(config.ConfigPath(), cfg); err != nil {
		t.Fatal(err)
	}
	store, err := state.NewStore(config.StateDir())
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "bin", "atc")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	p := startTestBoard(t, ctx, bin)
	spawn := func(workspace string) string {
		t.Helper()
		p.key("n")
		p.expect("New agent")
		p.key("1")
		p.expect("attached-" + workspace)
		id, err := os.ReadFile(filepath.Join(root, workspace+".id"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(id))
	}
	hook := func(id, event, payload string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, bin, "hook", "--session", id, "claude", event)
		cmd.Stdin = strings.NewReader(payload)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s hook: %v: %s", event, err, out)
		}
	}
	expectReply := func(id, reply string, seen bool) {
		t.Helper()
		s, err := store.Load(id)
		if err != nil || s.RawState != state.StateReady || s.LastReply != reply || s.SeenAfterComplete != seen {
			t.Fatalf("want reply %q, seen=%t for %s; got %+v (%v)", reply, seen, id, s, err)
		}
	}
	const mapKey = "\x1b[59;5u"
	openMap := func(want ...string) {
		t.Helper()
		p.key(mapKey)
		frame := ansi.Strip(p.expect("Esc/Ctrl+; close"))
		for _, text := range want {
			if !strings.Contains(frame, text) {
				t.Fatalf("first minimap frame missing %q: %s", text, frame)
			}
		}
	}

	p.expect("quit")
	sibling := spawn("sibling")
	p.key("\x1c")
	p.expect("quit")
	p.key("2")
	p.expect("▸ current")
	current := spawn("current")
	hook(sibling, "Stop", `{"last_assistant_message":"Sibling reply"}`)

	for _, dismiss := range []string{"\x1b", mapKey, "\r"} {
		hook(current, "Stop", `{"last_assistant_message":"Visible before opening"}`)
		expectReply(current, "Visible before opening", false)
		openMap("▸[–]", "claude · idle", "Visible before opening")
		p.key(dismiss)
		p.expect("attached-current")
		expectReply(current, "Visible before opening", true)
	}
	for _, attention := range []struct{ event, marker string }{{"ask", "[!]"}, {"perm", "[?]"}, {"err", "[×]"}} {
		hook(current, attention.event, "{}")
		openMap(attention.marker, "claude · "+attention.event)
		p.key("\x1b")
		p.expect("attached-current")
	}

	hook(current, "UserPromptSubmit", `{"prompt":"Another turn"}`)
	openMap("claude · working")
	hook(current, "Stop", `{"last_assistant_message":"Finished behind the map"}`)
	if frame := ansi.Strip(p.expect("Finished behind the map")); !strings.Contains(frame, "▸[✓]") {
		t.Fatalf("missing live unread completion: %s", frame)
	}
	p.key("k")
	if frame := ansi.Strip(p.expect("Sibling reply")); !strings.Contains(frame, "▸ ✓") {
		t.Fatalf("inspected sibling lost its unread marker: %s", frame)
	}
	expectReply(sibling, "Sibling reply", false)
	p.key("\r")
	p.expect("attached-sibling")
	expectReply(current, "Finished behind the map", false)

	// Opening from the sibling acknowledges its own earlier reply through the switch back.
	openMap("▸[–]", "Sibling reply")
	p.key("j")
	p.expect("Finished behind the map")
	p.key("\r")
	p.expect("attached-current")
	expectReply(sibling, "Sibling reply", true)
}
