package main_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Start in this package's own module, not the Git common directory: a linked
// worktree has its own sources and a .git file rather than a .git directory.
func TestRepoTestDiscipline(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatal(err)
	}
	today := time.Now().UTC().Format(time.DateOnly)
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "vendor" {
				return filepath.SkipDir
			}
			if path != root {
				// A checkout nested inside this one is checked separately.
				if _, err := os.Lstat(filepath.Join(path, ".git")); err == nil {
					return filepath.SkipDir
				} else if !os.IsNotExist(err) {
					return err
				}
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		switch strings.ToLower(filepath.Ext(rel)) {
		case ".png", ".gif":
			if !strings.HasPrefix(rel, "docs/") {
				t.Errorf("%s: write temporary images to /tmp, not the repository", rel)
			}
		case ".go":
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
			if err != nil {
				return err
			}
			report := func(pos token.Pos, message string) {
				t.Errorf("%s:%d: %s", rel, fset.PositionFor(pos, false).Line, message)
			}
			if strings.HasSuffix(rel, "_test.go") {
				if !strings.HasSuffix(file.Name.Name, "_test") {
					report(file.Name.Pos(), "use an external black-box test package")
				}
				if strings.HasPrefix(rel, "internal/state/") {
					report(file.Name.Pos(), "test state behavior through the CLI, TUI or hooks instead")
				}
				if strings.HasPrefix(rel, "internal/tui/") {
					checkTUITest(t, rel, fset, file, today)
				}
			} else {
				checkProductionFile(rel, file, report)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Limit the API check to explicit test-only exports and the concrete private
// helpers named by the rule. Whether other APIs or injection points belong in
// production is a design decision, not inferable from a function's signature.
func checkProductionFile(rel string, file *ast.File, report func(token.Pos, string)) {
	check := func(id *ast.Ident) {
		if id.IsExported() && (strings.HasSuffix(id.Name, "ForTest") || strings.HasSuffix(id.Name, "ForTesting")) {
			report(id.Pos(), "do not export test-only API "+id.Name)
		}
	}
	for _, decl := range file.Decls {
		switch decl := decl.(type) {
		case *ast.FuncDecl:
			check(decl.Name)
			if decl.Recv == nil {
				switch filepath.Dir(rel) + "/" + decl.Name.Name {
				case "internal/hooks/TitleFromPrompt", "internal/hooks/ClassifyErrorReason", "internal/zmx/MatchAncestorPID":
					report(decl.Name.Pos(), "keep helper "+decl.Name.Name+" unexported")
				}
			}
		case *ast.GenDecl:
			for _, spec := range decl.Specs {
				switch spec := spec.(type) {
				case *ast.TypeSpec:
					check(spec.Name)
				case *ast.ValueSpec:
					for _, name := range spec.Names {
						check(name)
					}
				}
			}
		}
	}
	if !strings.HasPrefix(rel, "internal/tui/") {
		return
	}
	// Reject direct uses of the old capture API and literal zmx history
	// commands. The end-to-end stale-terminal test covers the behavior.
	imports := map[string]string{}
	for _, spec := range file.Imports {
		path, _ := strconv.Unquote(spec.Path.Value)
		name := filepath.Base(path)
		if spec.Name != nil {
			name = spec.Name.Name
		}
		imports[name] = path
	}
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkg, ok := sel.X.(*ast.Ident)
		if !ok || pkg.Obj != nil { // a local receiver, not an imported package
			return true
		}
		switch imports[pkg.Name] {
		case "github.com/qixuan/atc/internal/zmx":
			if sel.Sel.Name == "History" || sel.Sel.Name == "CaptureTail" {
				report(call.Pos(), "derive agent status from hooks, not zmx terminal output")
			}
		case "os/exec":
			args := call.Args
			if sel.Sel.Name == "CommandContext" && len(args) > 0 {
				args = args[1:]
			} else if sel.Sel.Name != "Command" {
				return true
			}
			if len(args) >= 2 && stringLiteral(args[0]) == "zmx" && stringLiteral(args[1]) == "history" {
				report(call.Pos(), "derive agent status from hooks, not zmx terminal output")
			}
		}
		return true
	})
}

func stringLiteral(expr ast.Expr) string {
	if literal, ok := expr.(*ast.BasicLit); ok && literal.Kind == token.STRING {
		value, _ := strconv.Unquote(literal.Value)
		return value
	}
	return ""
}

var allowDirective = regexp.MustCompile(`^testguard:allow\s+(\S(?:.*\S)?)\s+expires:(\d{4}-\d{2}-\d{2})\s+approved:([^\s<>]+)$`)

func checkTUITest(t *testing.T, rel string, fset *token.FileSet, file *ast.File, today string) {
	t.Helper()
	// Ignore comments in the source scan, and accept directives only from
	// real line comments (never a string, the previous line, or //line).
	forbidden := map[int]string{}
	line := func(pos token.Pos) int { return fset.PositionFor(pos, false).Line }
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.Ident:
			if n.Name == "SetColorProfile" {
				forbidden[line(n.Pos())] = n.Name
			}
		case *ast.BasicLit:
			if n.Kind != token.STRING {
				break
			}
			for i, text := range strings.Split(n.Value, "\n") {
				// Quoted Go strings may spell the same escape in hex, octal
				// or Unicode. Raw strings retain their physical source lines.
				if strings.HasPrefix(n.Value, `"`) {
					text = stringLiteral(n)
				}
				for _, pattern := range []string{"48;2;", "38;2;", `\x1b[`, "\x1b["} {
					if strings.Contains(text, pattern) {
						forbidden[line(n.Pos())+i] = fmt.Sprintf("%q", pattern)
					}
				}
			}
		}
		return true
	})
	for _, group := range file.Comments {
		for _, comment := range group.List {
			text, ok := strings.CutPrefix(comment.Text, "//")
			text = strings.TrimSpace(text)
			if !ok || !strings.HasPrefix(text, "testguard:allow") {
				continue
			}
			n := line(comment.Pos())
			m := allowDirective.FindStringSubmatch(text)
			if m == nil || m[1] == "<reason>" {
				t.Errorf("%s:%d: exception requires a reason, expires:YYYY-MM-DD and approved:<name>", rel, n)
				continue
			}
			if _, err := time.Parse(time.DateOnly, m[2]); err != nil || m[2] < today {
				t.Errorf("%s:%d: invalid or expired exception date %s (UTC)", rel, n, m[2])
				continue
			}
			if _, ok := forbidden[n]; !ok {
				t.Errorf("%s:%d: exception must annotate the exact restricted line", rel, n)
			}
			delete(forbidden, n)
		}
	}
	for _, n := range slices.Sorted(maps.Keys(forbidden)) {
		t.Errorf("%s:%d: forbidden %s in TUI test; assert visible text or state instead", rel, n, forbidden[n])
	}
}

// Run the actual guard against disposable checkout layouts. No test needs to
// mutate the user's worktree, know a helper's implementation, or change time.
func TestGuardInLinkedCheckout(t *testing.T) {
	root := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module fixture\n")
	write(".git", "gitdir: /unused/common/worktrees/fixture\n")
	write("cmd/atc/main.go", "package main\n")
	write("nested/.git", "gitdir: /unused/common/worktrees/nested\n")
	write("nested/foreign.png", "")
	write("docs/diagram.png", "")
	const testFile = "internal/tui/board_test.go"
	allowed := " // testguard:allow fixture reason expires:" + time.Now().UTC().AddDate(0, 0, 1).Format(time.DateOnly) + " approved:fixture"
	write(testFile, "package tui_test\n// Explain 38;2; without asserting it.\nvar _ = \"48;2;\""+allowed+"\n")
	run := func() (string, error) {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestRepoTestDiscipline$")
		cmd.Dir = filepath.Join(root, "cmd/atc")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run(); err != nil {
		t.Fatalf("valid checkout: %v\n%s", err, out)
	}
	// A comment in a string, a neighboring directive, a placeholder or an
	// expired/impossible date must not authorize the restricted line.
	write(testFile, "package tui_test\n"+`var _ = "38;2;`+allowed+`"`+"\n"+allowed+"\n"+`var _ = "\033["`+"\n"+
		`var _ = "48;2;" // testguard:allow probe expires:2000-01-01 approved:fixture`+"\n"+
		`var _ = "38;2;" // testguard:allow probe expires:9999-02-30 approved:fixture`+"\n"+
		`var _ = "38;2;" // testguard:allow probe expires:9999-01-01 approved:<human>`+"\n")
	write("bad.GIF", "")
	write("internal/state/example_test.go", "package state\n")
	write("internal/tui/history.go", `package tui
import runner "os/exec"
var launch = runner.Command("zmx", "history")
func ResetForTest() {}
`)
	out, err := run()
	if err == nil {
		t.Fatal("guard accepted violations in the current checkout")
	}
	for _, want := range []string{testFile + ":2: forbidden", testFile + ":3: exception must annotate", testFile + ":4: forbidden", testFile + ":5: invalid or expired", testFile + ":6: invalid or expired", testFile + ":7: exception requires", "bad.GIF:", "external black-box", "test state behavior", "derive agent status from hooks", "do not export test-only API"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing guard diagnostic %q:\n%s", want, out)
		}
	}
}
