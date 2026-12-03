package hooks_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/qixuan/atc/internal/hooks"
)

func TestSetupResumedActivityHooksPreservesOtherCommands(t *testing.T) {
	for _, tc := range []struct{ agent, path, event string }{
		{"claude", ".claude/settings.json", "PreToolUse"},
		{"codex", ".codex/hooks.json", "PreModelRequest"},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			file := filepath.Join(home, tc.path)
			if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
				t.Fatal(err)
			}
			args := " hook " + tc.agent + " " + tc.event
			audit := "company-audit hook --event " + tc.event
			fixture := fmt.Sprintf(`{"hooks":{%q:[{"matcher":"Bash","hooks":[
				{"type":"command","command":%q},{"type":"command","command":%q}]}]}}`,
				tc.event, audit, "'/old install/atc'"+args)
			if err := os.WriteFile(file, []byte(fixture), 0600); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if _, err := hooks.SetupAll("/new install/atc", false); err != nil {
					t.Fatal(err)
				}
			}
			b, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var installed struct {
				Hooks map[string][]struct {
					Matcher string
					Hooks   []struct{ Command string }
				}
			}
			if err := json.Unmarshal(b, &installed); err != nil {
				t.Fatal(err)
			}
			commands := make(map[string][]string)
			for _, group := range installed.Hooks[tc.event] {
				for _, h := range group.Hooks {
					commands[group.Matcher] = append(commands[group.Matcher], h.Command)
				}
			}
			want := map[string][]string{"Bash": {audit}, "": {"'/new install/atc'" + args}}
			if !reflect.DeepEqual(commands, want) {
				t.Fatalf("installed %s commands by matcher: got %v, want %v", tc.event, commands, want)
			}
		})
	}
}
