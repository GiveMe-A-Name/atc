package tui_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/qixuan/atc/internal/config"
	"github.com/qixuan/atc/internal/state"
	"github.com/qixuan/atc/internal/tui"
)

func TestWorkspacePickerSearchAndDirectPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GOMODCACHE", filepath.Join(home, "custom-modules"))
	dirs := []string{"work/api", "personal/api", "another/personal/api", "projects/A/.git/info", "projects/A/output/kept/reincluded", "projects/A/output/hiddenoutput", "projects/A/dist/hiddendist", "projects/A/src/cache/hiddencache", "projects/A/docs/cache/keepcache", "projects/A/excluded/localexclude", "projects/B/.git", "projects/B/dist/keepdist", "projects/B/node_modules/hiddennode", ".config/nvim", "custom-modules/hiddenmod", "Library/maclibrary", "projects/B/Library/keeplibrary", "projects/B/权限-文档"}
	for _, dir := range dirs {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{"projects/A/.gitignore": "dist/\noutput/**\n!output/kept/\n!output/kept/**\n", "projects/A/src/.gitignore": "cache/\n", "projects/A/.git/info/exclude": "excluded/\n", "projects/B/plainfile": "file content"}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(home, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	cfg := config.Config{Sectors: []config.Sector{{Name: "api", Path: filepath.Join(home, "work/api")}}}
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	store, err := state.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	board := tui.New(cfg, cfgPath, store)
	defer board.Close()
	resized, _ := board.Update(tea.WindowSizeMsg{Width: 100, Height: 27})
	board = resized.(tui.Model)
	advance := func(cmd tea.Cmd) {
		t.Helper()
		for cmd != nil {
			updated, next := board.Update(cmd())
			board = updated.(tui.Model)
			cmd = next
		}
	}
	press := func(key string) { t.Helper(); var cmd tea.Cmd; board, cmd = boardKey(board, key); advance(cmd) }
	query := func(q string) {
		t.Helper()
		cleared, cmd := board.Update(tea.KeyMsg{Type: tea.KeyCtrlU})
		board = cleared.(tui.Model)
		advance(cmd)
		press(q)
	}
	view := func() string { return ansi.Strip(board.View()) }
	// Input is available before discovery runs. Old batches must not enter a reopened picker.
	var old, scan tea.Cmd
	board, old = boardKey(board, "N")
	press("esc")
	board, scan = boardKey(board, "N")
	press("api")
	advance(old)
	if strings.Contains(view(), "~/personal/api") {
		t.Fatalf("stale search updated reopened picker:\n%s", view())
	}
	advance(scan)
	for _, s := range []string{"Add workspace", "~/personal/api", "~/work/api", "Already added"} {
		if !strings.Contains(view(), s) {
			t.Fatalf("missing %q:\n%s", s, view())
		}
	}
	for _, needle := range []string{"hiddendist", "hiddenoutput", "hiddencache", "hiddennode", "hiddenmod", "localexclude", "nvim", "plainfile"} {
		query(needle)
		if !strings.Contains(view(), "No matching folders") {
			t.Fatalf("expected %q excluded:\n%s", needle, view())
		}
	}
	if runtime.GOOS == "darwin" {
		query("maclibrary")
		if !strings.Contains(view(), "No matching folders") {
			t.Fatalf("home Library included:\n%s", view())
		}
	}
	for _, needle := range []string{"keepdist", "reincluded", "keepcache", "keeplibrary", "文档"} {
		query(needle)
		if !strings.Contains(view(), needle) || strings.Contains(view(), "No matching folders") {
			t.Fatalf("expected result for %q:\n%s", needle, view())
		}
	}
	query("api")
	press("down")
	press("up")
	press("enter")
	got, err := config.LoadFrom(cfgPath)
	if err != nil || len(got.Sectors) != 2 || got.Sectors[1].Name != "personal/api" || got.Sectors[1].Path != filepath.Join(home, "personal/api") {
		t.Fatalf("search registered %+v, %v", got.Sectors, err)
	}
	press("N")
	press("~/.config/missing")
	if !strings.Contains(view(), "path not found") {
		t.Fatalf("missing path feedback:\n%s", view())
	}
	press("enter")
	if !strings.Contains(view(), "Add workspace") {
		t.Fatal("invalid path closed the picker")
	}
	query("mine: ")
	press("enter")
	if !strings.Contains(view(), "workspace path is empty") {
		t.Fatalf("empty alias path: %s", view())
	}
	query("~/.config/nvim ")
	press("enter")
	if !strings.Contains(view(), "Add workspace") {
		t.Fatal("added a different path after trimming the input")
	}
	query("~/.config/nvim")
	if !strings.Contains(view(), "Folder exists") || strings.Contains(view(), "Workspace name") {
		t.Fatalf("direct path:\n%s", view())
	}
	press("enter")
	got, err = config.LoadFrom(cfgPath)
	if err != nil || len(got.Sectors) != 3 || got.Sectors[2].Name != "nvim" {
		t.Fatalf("filtered path registration: %+v %v", got.Sectors, err)
	}
	press("N")
	press("another/personal")
	press("esc")
	if strings.Contains(view(), "Add workspace") || !strings.Contains(view(), "▸ nvim") {
		t.Fatalf("cancel moved focus:\n%s", view())
	}
}
