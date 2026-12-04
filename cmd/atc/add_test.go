package main_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/qixuan/atc/internal/config"
)

func TestAddUsesShortestAvailableSuffixAcrossProcesses(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "atc")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "settings"))
	t.Setenv("HOME", root)
	add := func(rel string, alias ...string) (string, error) {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(path, 0o755); err != nil {
			return "", err
		}
		args := append([]string{"add", path}, alias...)
		out, err := exec.Command(bin, args...).CombinedOutput()
		return string(out), err
	}
	for _, tc := range []struct{ path, want string }{
		{"work/api", "api"}, {"personal/api", "personal/api"}, {"lab/personal/api", "lab/personal/api"},
	} {
		out, err := add(tc.path)
		if err != nil || !strings.Contains(out, `"`+tc.want+`"`) {
			t.Fatalf("add %s: %s, %v", tc.path, out, err)
		}
	}
	if out, err := add("clients/api", "service"); err != nil || !strings.Contains(out, `"service"`) {
		t.Fatalf("explicit name: %s, %v", out, err)
	}
	if out, err := add("duplicate/api", "service"); err == nil || !strings.Contains(out, "already exists") {
		t.Fatalf("explicit conflict: %s, %v", out, err)
	}
	if out, err := add("work/api", "again"); err == nil || !strings.Contains(out, "already registered") {
		t.Fatalf("duplicate directory: %s, %v", out, err)
	}
	if out, err := add("special/目录\vtest "); err != nil {
		t.Fatalf("literal folder: %s, %v", out, err)
	}
	// A later command must still be able to parse the saved config.
	parents := []string{"a", "b", "c", "d"}
	finished := make(chan error, len(parents))
	for _, parent := range parents {
		go func() { _, err := add(parent + "/api"); finished <- err }()
	}
	for range parents {
		if err := <-finished; err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.LoadFrom(config.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	literal := config.Sector{Name: "目录\vtest ", Path: filepath.Join(root, "special/目录\vtest ")}
	if !slices.Contains(cfg.Sectors, literal) {
		t.Fatalf("literal directory did not round-trip: %+v", cfg.Sectors)
	}
	for _, parent := range parents {
		found := false
		for _, sec := range cfg.Sectors {
			if sec.Name == parent+"/api" && sec.Path == filepath.Join(root, parent, "api") {
				found = true
			}
		}
		if !found {
			t.Fatalf("lost concurrent addition %s: %+v", parent, cfg.Sectors)
		}
	}
}
