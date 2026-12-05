package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type deliveryFixture struct {
	dir, helper string
	run         func(cwd, wantError string, args ...string) string
	write       func(cwd, file, content string)
}

func newDeliveryFixture(t *testing.T) deliveryFixture {
	t.Helper()
	helper, err := filepath.Abs("delivery")
	if err != nil {
		t.Fatal(err)
	}
	// All refs, index operations and commits belong to this disposable repo.
	// Ignore inherited Git paths, hooks and user config; no remote is contacted.
	dir := t.TempDir()
	var env []string
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "GIT_") && !strings.HasPrefix(v, "HOME=") && !strings.HasPrefix(v, "XDG_CONFIG_HOME=") {
			env = append(env, v)
		}
	}
	env = append(env, "HOME="+dir, "XDG_CONFIG_HOME="+dir, "GIT_CONFIG_NOSYSTEM=1", "GIT_ALLOW_PROTOCOL=", "PATH="+dir+":"+os.Getenv("PATH"))
	run := func(cwd, wantError string, args ...string) string {
		t.Helper()
		c := exec.Command(args[0], args[1:]...)
		c.Dir, c.Env = cwd, env
		out, err := c.CombinedOutput()
		if (err == nil) != (wantError == "") || !strings.Contains(string(out), wantError) {
			t.Fatalf("%q in %q: %v (wanted error %q)\n%s", args, cwd, err, wantError, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(cwd, file, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(cwd, file), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return deliveryFixture{dir, helper, run, write}
}

func TestDeliveryGuards(t *testing.T) {
	f := newDeliveryFixture(t)
	dir, helper, run, write := f.dir, f.helper, f.run, f.write
	primary := filepath.Join(dir, "fixture")
	task := filepath.Join(dir, "task checkout")
	run(dir, "", "git", "init", "-b", "fixture", primary)
	run(primary, "", "git", "config", "user.name", "Fixture")
	run(primary, "", "git", "config", "user.email", "fixture@example.invalid")
	run(primary, "", "git", "config", "status.showUntrackedFiles", "no")
	write(primary, "tracked", "original\n")
	run(primary, "", "git", "add", "tracked")
	run(primary, "", "git", "commit", "-m", "base")
	base := run(primary, "", "git", "rev-parse", "HEAD")
	run(primary, "", "git", "update-ref", "refs/remotes/origin/main", base)
	run(primary, "", "git", "worktree", "add", "--no-track", "-b", "task", task, base)

	run(primary, "separate linked worktree", helper, "start", "fixture")
	run(task, "expected task branch", helper, "start", "wrong")
	run(task, "", "git", "switch", "--detach")
	run(task, "detached HEAD", helper, "start", "task")
	run(task, "", "git", "switch", "--orphan", "main") // unborn; never write a main ref
	run(task, "main is not a task branch", helper, "start", "main")
	run(task, "", "git", "switch", "task")
	root := run(task, "", "git", "rev-parse", "--show-toplevel")
	if got := run(task, "", helper, "start", "task"); got != "worktree="+root+"\nbranch=task\nbase="+base {
		t.Fatalf("incorrect start record: %q", got)
	}
	run(task, "no staged changes", helper, "review", "task", base)
	run(task, "full recorded commit ID", helper, "review", "task", "HEAD")

	// A local tracking ref can advance after start. Review must continue using
	// the captured base, not origin/main, and must reject an unrelated tip.
	run(primary, "", "git", "commit", "--allow-empty", "-m", "advance fixture")
	advanced := run(primary, "", "git", "rev-parse", "HEAD")
	run(primary, "", "git", "update-ref", "refs/remotes/origin/main", advanced)
	run(task, "does not match local origin/main", helper, "start", "task")
	run(task, "HEAD must equal the review base", helper, "review", "task", advanced)

	write(task, "binary input", "\x00\xff")
	run(task, "not clean", helper, "start", "task")
	run(task, "untracked files", helper, "review", "task", base)
	run(task, "", "git", "add", "binary input")
	run(task, "not clean", helper, "start", "task")
	write(task, "tracked", "change to review\n")
	run(task, "unstaged", helper, "review", "task", base)
	run(task, "", "git", "add", "tracked")
	sub := filepath.Join(task, "subdir")
	if err := os.Mkdir(sub, 0755); err != nil {
		t.Fatal(err)
	}
	record, patch, ok := strings.Cut(run(sub, "", helper, "review", "task", base), "\n\n")
	tree, hasTree := strings.CutPrefix(record, "base="+base+"\ntree=")
	if !ok || !hasTree || !strings.Contains(patch+"\n", "\n+change to review\n") || !strings.Contains(patch, "GIT binary patch") {
		t.Fatalf("incomplete review record or patch:\n%s\n%s", record, patch)
	}
	run(task, "not clean", helper, "verify-head", "task", base, tree) // still staged
	run(task, "", "git", "commit", "-m", "reviewed content")
	head := run(task, "", "git", "rev-parse", "HEAD")
	if got := run(task, "", helper, "verify-head", "task", base, tree); got != "branch=task\nbase="+base+"\nhead="+head {
		t.Fatalf("incorrect head record: %q", got)
	}
	write(task, "tracked", "unreviewed replacement\n")
	run(task, "not clean", helper, "verify-head", "task", base, tree)
	run(task, "", "git", "add", "tracked")
	followTree := run(task, "", "git", "write-tree")
	if got := run(task, "", helper, "review", "task", head); !strings.HasPrefix(got, "base="+head+"\ntree="+followTree+"\n") {
		t.Fatalf("follow-up review must start at the previously verified head: %s", got)
	}
	run(task, "", "git", "commit", "-m", "reviewed follow-up")
	run(task, "", helper, "verify-head", "task", head, followTree)
	run(task, "does not contain the reviewed changes", helper, "verify-head", "task", head, tree)

	// The net tree can match a legitimate review while an intermediate commit
	// still exposes a file omitted from the patch.
	write(task, "local-only.fixture", "synthetic private marker\n")
	run(task, "", "git", "add", "local-only.fixture")
	run(task, "", "git", "commit", "-m", "intermediate content")
	intermediate := run(task, "", "git", "rev-parse", "HEAD")
	run(task, "", "git", "rm", "local-only.fixture")
	run(task, "HEAD must equal the review base", helper, "review", "task", head)
	run(task, "", "git", "commit", "-m", "remove intermediate content from tip")
	run(task, "single-parent commit directly on the review base", helper, "verify-head", "task", head, followTree)

	// Checking only the first parent would admit unreviewed side history too.
	merge := run(task, "", "git", "commit-tree", followTree, "-p", head, "-p", intermediate, "-m", "two parents")
	run(task, "", "git", "switch", "-c", "two-parents", merge)
	run(task, "single-parent commit directly on the review base", helper, "verify-head", "two-parents", head, followTree)
}

func TestDeliveryRebuild(t *testing.T) {
	f := newDeliveryFixture(t)
	repo := filepath.Join(f.dir, "disposable main")
	f.run(f.dir, "", "git", "init", "-b", "main", repo)
	git := func(args ...string) string { return f.run(repo, "", append([]string{"git"}, args...)...) }
	git("config", "user.name", "Fixture")
	git("config", "user.email", "fixture@example.invalid")
	commit := func(msg string) string {
		git("add", "-A")
		git("commit", "-m", msg)
		return git("rev-parse", "HEAD")
	}
	syncRef := func() { git("update-ref", "refs/remotes/origin/main", "HEAD") }
	rebuild := func(wantError, before, merge string) string {
		return f.run(repo, wantError, f.helper, "rebuild", before, merge)
	}
	old := func() { f.write(repo, "atc", "old executable") }
	unchanged := func() {
		t.Helper()
		if out, err := os.ReadFile(filepath.Join(repo, "atc")); err != nil || string(out) != "old executable" {
			t.Fatalf("old output not preserved: %q, %v", out, err)
		}
	}
	built := func(before, merge string) {
		t.Helper()
		old()
		if out := rebuild("", before, merge); !strings.Contains(out, "Rebuilt ./atc at "+git("rev-parse", "HEAD")) {
			t.Fatalf("missing rebuild confirmation: %s", out)
		}
		f.run(repo, "", "./atc", "--help")
	}
	remove := func(path string) {
		t.Helper()
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	f.write(f.dir, "go", `#!/bin/sh
set -eu
[ "$GOPROXY:$GONOPROXY:$GOTOOLCHAIN" = off:none:local ]
[ "$#" = 5 ] && [ "$1 $2 $3 $5" = 'build -mod=readonly -o ./cmd/atc' ] || exit 2
[ ! -e "$HOME/fail-build" ]
printf '%s\n' '#!/bin/sh' '[ "$1" = --help ] && [ ! -e "$HOME/fail-help" ]' > "$4"
chmod +x "$4"
`)
	if err := os.Chmod(filepath.Join(f.dir, "go"), 0755); err != nil {
		t.Fatal(err)
	}
	f.write(repo, ".gitignore", "/atc\n")
	base := commit("base")
	syncRef()
	side := git("commit-tree", "HEAD^{tree}", "-p", base, "-m", "not on main")
	rebuild("does not contain the merge", base, side)
	rebuild("invalid pre-merge base", base, base)

	if err := os.Mkdir(filepath.Join(repo, "nested"), 0755); err != nil {
		t.Fatal(err)
	}
	const source = "nested/with space\nand newline.go"
	f.write(repo, source, "added")
	added := commit("add Go file")
	rebuild("does not match local origin/main", base, added)
	syncRef()
	git("switch", "-c", "not-main")
	rebuild("requires the main checkout", base, added)
	git("switch", "main")
	rebuild("full recorded commit ID", base, "HEAD")
	f.write(repo, "leftover", "keep")
	rebuild("not clean", base, added)
	remove(filepath.Join(repo, "leftover"))
	old()
	for _, tc := range []struct{ marker, message string }{{"fail-build", "Go build failed"}, {"fail-help", "help check"}} {
		f.write(f.dir, tc.marker, "fail")
		rebuild(tc.message, base, added)
		unchanged()
		remove(filepath.Join(f.dir, tc.marker))
	}
	built(base, added)
	f.write(repo, "notes", "non-Go change")
	docs := commit("docs only")
	syncRef()
	built(base, docs) // a multi-commit integration ending in a non-Go commit
	f.write(repo, source, "modified")
	modified := commit("modify Go file")
	syncRef()
	built(docs, modified)
	old()
	if out := rebuild("", added, docs); !strings.Contains(out, "skipped rebuild") {
		t.Fatalf("later Go changes on main must not trigger a build for a docs-only PR: %s", out)
	}
	unchanged()
	git("mv", source, "notes.bin")
	away := commit("rename away from Go")
	syncRef()
	built(modified, away)
	git("mv", "notes.bin", "new.go")
	into := commit("rename into Go")
	syncRef()
	built(away, into)
	git("rm", "new.go")
	deleted := commit("delete Go file")
	syncRef()
	built(into, deleted)

	remove(filepath.Join(repo, "atc"))
	if err := os.Symlink("notes", filepath.Join(repo, "atc")); err != nil {
		t.Fatal(err)
	}
	rebuild("not a regular file", into, deleted)
	remove(filepath.Join(repo, "atc"))
	old()
	git("add", "-f", "atc")
	commit("tracked atc must never be overwritten")
	syncRef()
	rebuild("ignored and untracked", into, deleted)
	unchanged()
}
