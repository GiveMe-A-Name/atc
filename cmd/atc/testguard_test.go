package main_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

var (
	// Pure internal plumbing packages whose behavior must be exercised through
	// user-facing entrypoints (internal/tui, internal/hooks, or cmd/atc).
	noDirectTestsDirs = []string{
		"internal/state",
	}

	// Brittle styling / ANSI internals that break whenever visuals are tweaked.
	forbiddenTUITestPatterns = []struct {
		pattern string
		advice  string
	}{
		{"48;2;", "assert visible text/state in View(), not raw RGB ANSI background codes"},
		{"38;2;", "assert visible text/state in View(), not raw RGB ANSI foreground codes"},
		{`\x1b[`, "assert visible text/state in View(), not raw ANSI escape sequences"},
		{"SetColorProfile", "assert visible behavior in View(), not lipgloss color-profile internals"},
	}

	allowDirectiveRe = regexp.MustCompile(`//\s*testguard:allow\s+.+\s+expires:(\d{4}-\d{2}-\d{2})\s+approved:\S+`)
)

// TestRepoTestDiscipline enforces user-facing black-box testing across the repo
// automatically on every `go test ./...` run. See AGENTS.md for the rule table.
func TestRepoTestDiscipline(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("expected go.mod at %s: %v", root, err)
	}

	var violations []string
	fset := token.NewFileSet()

	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)

		// Rule 1: No direct unit test files inside internal plumbing packages.
		dir := filepath.ToSlash(filepath.Dir(rel))
		for _, blocked := range noDirectTestsDirs {
			if dir == blocked || strings.HasPrefix(dir, blocked+"/") {
				violations = append(violations,
					rel+": internal plumbing package "+blocked+" must not have direct unit tests; "+
						"test user-facing behavior through internal/tui, internal/hooks, or cmd/atc instead (see AGENTS.md)")
			}
		}

		// Rule 2: Every *_test.go must use an external black-box package (<pkg>_test)
		// so the Go compiler blocks testing unexported helpers and private struct fields.
		parsed, err := parser.ParseFile(fset, path, nil, parser.PackageClauseOnly)
		if err != nil {
			violations = append(violations, rel+": failed to parse package clause: "+err.Error())
			return nil
		}
		if !strings.HasSuffix(parsed.Name.Name, "_test") {
			violations = append(violations,
				rel+": use black-box package "+parsed.Name.Name+"_test instead of white-box package "+parsed.Name.Name+
					" so tests only exercise exported external behavior (see AGENTS.md)")
		}

		// Rule 3: TUI tests must not assert raw ANSI escape codes or lipgloss color profiles.
		if strings.HasPrefix(rel, "internal/tui/") {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for i, line := range strings.Split(string(data), "\n") {
				if isAllowedLine(line, time.Now()) {
					continue
				}
				for _, rule := range forbiddenTUITestPatterns {
					if strings.Contains(line, rule.pattern) {
						violations = append(violations,
							rel+":"+itoa(i+1)+": forbidden "+rule.pattern+" in TUI test — "+rule.advice+" (see AGENTS.md)")
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk repo: %v", err)
	}

	if len(violations) > 0 {
		t.Fatalf("test discipline violations found:\n- %s", strings.Join(violations, "\n- "))
	}
}

func isAllowedLine(line string, now time.Time) bool {
	m := allowDirectiveRe.FindStringSubmatch(line)
	if len(m) != 2 {
		return false
	}
	exp, err := time.Parse("2006-01-02", m[1])
	if err != nil {
		return false
	}
	return !now.After(exp.Add(24 * time.Hour))
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
