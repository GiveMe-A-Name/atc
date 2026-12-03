package main_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetupHooksUsesLinkedHomebrewBinary(t *testing.T) {
	prefix, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	prefix = filepath.Join(prefix, "brew prefix")
	keg := filepath.Join(prefix, "Cellar", "atc", "0.1.0", "bin", "atc")
	link := filepath.Join(prefix, "bin", "atc")
	for _, bin := range []string{keg, link} {
		if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("go", "build", "-o", keg, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	if err := os.Symlink(keg, link); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	check := func(want string, args ...string) {
		t.Helper()
		if out, err := exec.Command(keg, append([]string{"setup-hooks"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("setup-hooks: %v: %s", err, out)
		}
		for _, path := range []string{".claude/settings.json", ".codex/hooks.json", ".gemini/config/hooks.json"} {
			data, err := os.ReadFile(filepath.Join(home, path))
			if err != nil || !strings.Contains(string(data), "'"+want+"' hook ") {
				t.Fatalf("%s: expected hook path %s: %v\n%s", path, want, err, data)
			}
		}
	}
	check(link)
	check(keg, "--bin", keg)
	// A different atc at the prefix path must not hijack this installation's hooks.
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(link, []byte("another binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	check(keg)
	// Homebrew can still maintain opt/atc even when the prefix bin is unlinked or shadowed.
	opt := filepath.Join(prefix, "opt", "atc")
	if err := os.MkdirAll(filepath.Dir(opt), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(filepath.Dir(keg)), opt); err != nil {
		t.Fatal(err)
	}
	check(filepath.Join(opt, "bin", "atc"))
}
