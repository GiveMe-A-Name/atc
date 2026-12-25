package main_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/qixuan/atc/internal/state"
)

func TestBoardCardFocus(t *testing.T) {
	if _, err := exec.LookPath("zmx"); err != nil {
		t.Skip("requires zmx")
	}
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("XDG_STATE_HOME", root)
	t.Setenv("TERM", "xterm-256color")
	dir := filepath.Join(root, "atc")
	store, err := state.NewStore(filepath.Join(dir, "zmx-sessions"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := fmt.Sprintf("[[sectors]]\nname='test'\npath=%q\n", root)
	cfg += fmt.Sprintf("[[sectors]]\nname='other'\npath=%q\n", filepath.Join(root, "other"))
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	for i, title := range []string{"Selected", "Running", "Resting", "Unread", "Question", "Permission", "Failure"} {
		s := state.Session{ID: state.NewID(), Sector: "test", Agent: "codex", Title: title, CreatedAt: time.Now().Add(time.Duration(i+1) * time.Hour)}
		switch title {
		case "Running":
			s.SetWorking()
		case "Resting":
			s.SetReady(time.Now())
			s.SetLastReply("seen response")
			s.MarkSeen()
		case "Unread":
			s.SetReady(time.Now())
			s.SetLastReply("fresh answer")
		case "Question":
			s.SetAsk("pick one")
		case "Permission":
			s.SetPerm("allow tool")
		case "Failure":
			s.SetErr("bad exit")
		default:
			s.SetIdle()
		}
		if err := store.Save(s); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(root, "board")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	const events = "\x1b[?3u"
	const graphics = "\x1b_Gi=71;OK\x1b\\"
	for _, tc := range []struct{ name, reply string }{{"keyboard only", events}, {"graphics only", graphics}, {"both", events + graphics}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			p := startTestBoard(t, ctx, bin)
			initial := p.expect("bad exit")
			if !strings.Contains(ansi.Strip(initial), "seen response") {
				t.Fatal("missing ordinary text before capability replies")
			}
			p.key(tc.reply)
			if tc.name != "both" {
				p.key("j")
				p.expect("Running")
				p.key("k")
				screen := p.expect("Running")
				if strings.Contains(screen, "a=T,") {
					t.Fatal("graphics enabled without both capabilities")
				}
				p.quit()
				return
			}
			screen := p.expect("show all")
			text := ansi.Strip(screen)
			for _, want := range []string{"Selected", "fresh answer", "pick one", "allow tool", "bad exit"} {
				if !strings.Contains(text, want) {
					t.Fatalf("missing %s in %s", want, text)
				}
			}
			for _, hidden := range []string{"Running", "Resting", "seen response"} {
				if strings.Contains(text, hidden) {
					t.Fatalf("exposed %s", hidden)
				}
			}
			// The terminal must receive actual, nonempty PNGs for both rows of each card.
			checkBlurImages(t, screen, 4)
			p.key("\x1b[1;1:1B")
			p.expect("Running")
			p.key("\x1b[1;1:2B")
			p.expect("seen response")
			p.key("\x1b[1;1:3B\x1b[1;1:1A\x1b[1;1:3A")
			p.expect("Running")
			p.key("f")
			screen = p.expect("blur cards")
			if !strings.Contains(ansi.Strip(screen), "Selected") || !strings.Contains(ansi.Strip(screen), "seen response") {
				t.Fatal("toggle did not reveal idle cards")
			}
			p.key("f") // auto-repeat before the release must not toggle again
			p.key("\x1b")
			time.Sleep(50 * time.Millisecond)
			p.key("[102;")
			time.Sleep(100 * time.Millisecond) // separate PTY reads
			p.key("1:3u")
			// Use the actual Ghostty press and release sequences. Leaving the
			// workspace and returning forces a fresh render after f was released.
			p.key("\x1b[1;1:1C\x1b[1;1:3C")
			p.expect("other  0 agents")
			p.key("\x1b[1;1:1D\x1b[1;1:3D")
			screen = p.expect("blur cards")
			if !strings.Contains(ansi.Strip(screen), "seen response") || strings.Contains(screen, "a=T,") {
				t.Fatal("reveal did not persist across release and navigation")
			}
			p.key("f\x1b[102;1:3u")
			// Returning selects a pending question, leaving all three background cards blurred.
			checkBlurImages(t, p.expect("show all"), 6)
			p.key("n")
			p.expect("New agent")
			p.key("\x1b[27u\x1b[27;1:3u") // a quick Escape tap in one read
			p.expect("show all")
			p.quit()
		})
	}
}

func checkBlurImages(t *testing.T, screen string, count int) {
	t.Helper()
	chunks := regexp.MustCompile("\x1b_G([^;]+);([A-Za-z0-9+/=]+)\x1b\\\\").FindAllStringSubmatch(screen, -1)
	var data strings.Builder
	for _, chunk := range chunks {
		data.WriteString(chunk[2])
		if strings.Contains(chunk[1], "m=1") {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(data.String())
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		var visible bool
		for y := 0; y < img.Bounds().Dy() && !visible; y++ {
			for x := 0; x < img.Bounds().Dx(); x++ {
				_, _, _, alpha := img.At(x, y).RGBA()
				if alpha > 0 && alpha < 65535 {
					visible = true
					break
				}
			}
		}
		if !visible {
			t.Fatal("missing translucent text")
		}
		data.Reset()
		count--
	}
	if count != 0 {
		t.Fatalf("unexpected image count, difference %d", count)
	}
}
