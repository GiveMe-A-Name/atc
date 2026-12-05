package scripts_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestFileRequirement(t *testing.T) {
	const (
		title  = `Show the "waiting" sessions`
		body   = "Decision: Pending\n\n## Problem\n\nA session waits.\nNobody sees it.\n\n## Expected outcome\n\nShow which session needs attention.\n"
		url    = "https://example.invalid/issues/7"
		issue  = `{"title":"An older closed idea","url":"` + url + `"}`
		hit    = `[` + issue + `]`
		newURL = "https://example.invalid/issues/8\n"
	)
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(err)
	}
	// PATH contains only python3 and our fake gh: even publishing from a test cannot reach GitHub.
	bin := t.TempDir()
	if err := os.Symlink(python, filepath.Join(bin, "python3")); err != nil {
		t.Fatal(err)
	}
	const fake = `#!/usr/bin/env python3
import json, os, sys
with open(os.environ["LOG"], "a") as log:
    print(json.dumps({"args":sys.argv[1:], "body":sys.stdin.read(), "cwd":os.getcwd(), "repo":os.getenv("GH_REPO")}), file=log)
if sys.argv[1:3] == ["issue", "list"]:
    if os.environ["HITS"] == "fail": sys.exit(13)
    print(os.environ["HITS"])
elif sys.argv[1:3] == ["issue", "create"]:
    print("https://example.invalid/issues/8")
else:
    sys.exit("unexpected gh command")
`
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(fake), 0755); err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs("file-requirement.py")
	if err != nil {
		t.Fatal(err)
	}
	// Read both non-Go inputs so Go's test cache notices changes to them.
	for _, path := range []string{script, "../.github/ISSUE_TEMPLATE/requirement.md"} {
		if _, err := os.ReadFile(path); err != nil {
			t.Fatal(err)
		}
	}
	root, err := filepath.EvalSymlinks(filepath.Dir(filepath.Dir(script)))
	if err != nil {
		t.Fatal(err)
	}
	checks := []string{"--approved", "--check", "Select the board; see the waiting session.", "--source", url}
	approvedBody := strings.Replace(body, "Pending", "Approved", 1) + "\n## Acceptance\n\n- [ ] Select the board; see the waiting session.\n\n## Source (optional)\n\n" + url + "\n"
	for _, tc := range []struct {
		name     string
		flags    []string
		hits     string
		wantOut  string
		wantErr  bool
		calls    int // none, search only, or search then create
		wantBody string
	}{
		{"default draft", nil, "", title + "\n\n" + body, false, 0, ""},
		{"approved draft", append([]string{"--draft"}, checks...), "", title + "\n\n" + approvedBody, false, 0, ""},
		{"publish pending", []string{"--publish"}, "[]", newURL, false, 2, body},
		{"candidate blocks publish", []string{"--publish"}, hit, url + "\n", true, 1, ""},
		{"unreviewed hit still blocks", []string{"--publish", "--distinct-from", url + "0"}, hit, url + "\n", true, 1, ""},
		{"reviewed unrelated", []string{"--publish", "--distinct-from", url}, hit, newURL, false, 2, body},
		{"publish separately approved work", append([]string{"--publish"}, checks...), "[]", newURL, false, 2, approvedBody},
		{"truncated search", []string{"--publish", "--distinct-from", url}, "[" + strings.Repeat(issue+",", 99) + issue + "]", "", true, 1, ""},
		{"search fails", []string{"--publish"}, "fail", "", true, 1, ""},
		{"bad search response", []string{"--publish"}, "null", "", true, 1, ""},
		{"approval needs check", []string{"--approved", "--publish"}, "", "", true, 0, ""},
		{"conflicting modes", []string{"--draft", "--publish"}, "", "", true, 0, ""},
		{"no abbreviated publish", []string{"--pub"}, "", "", true, 0, ""},
		{"multiline title", []string{"--title", "two\nlines", "--publish"}, "", "", true, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			log := filepath.Join(dir, "gh-log")
			args := []string{"--title", title, "--problem", "A session waits.\nNobody sees it.", "--outcome", "Show which session needs attention.", "--keywords", "waiting sessions"}
			cmd := exec.Command(script, append(args, tc.flags...)...)
			cmd.Dir = dir // gh must run from the helper's repository, not the caller's directory.
			cmd.Env = []string{"PATH=" + bin, "HOME=" + dir, "LOG=" + log, "HITS=" + tc.hits, "GH_REPO=wrong/repo"}
			out, err := cmd.Output()
			if (err != nil) != tc.wantErr || string(out) != tc.wantOut {
				t.Fatalf("got %q (%v), want %q (error: %t)", out, err, tc.wantOut, tc.wantErr)
			}
			data, err := os.ReadFile(log)
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			calls := strings.FieldsFunc(string(data), func(r rune) bool { return r == '\n' })
			if len(calls) != tc.calls {
				t.Fatalf("wanted %d gh calls, got %s", tc.calls, data)
			}
			for i, raw := range calls {
				var call struct {
					Args            []string
					Body, Cwd, Repo string
				}
				if err := json.Unmarshal([]byte(raw), &call); err != nil {
					t.Fatal(err)
				}
				if call.Cwd != root || call.Repo != "" {
					t.Fatalf("wrong gh repository context: %+v", call)
				}
				if i == 0 {
					if !slices.Equal(call.Args, []string{"issue", "list", "--state", "all", "--search", "waiting sessions", "--json", "url,title", "--limit", "100"}) || call.Body != "" {
						t.Fatalf("wrong search: %+v", call)
					}
				} else if !slices.Equal(call.Args, []string{"issue", "create", "--title", title, "--body-file", "-"}) || call.Body != tc.wantBody {
					t.Fatalf("wrong issue title or stdin: %+v", call)
				}
			}
		})
	}
}
