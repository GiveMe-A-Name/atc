package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qixuan/atc/internal/config"
)

func TestLegacySweepSettingIsIgnoredAndDroppedOnSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("sweep_minutes = 60\ndefault_agent = 'codex'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadFrom(path)
	if err != nil || cfg.DefaultAgent != "codex" {
		t.Fatalf("load legacy config: default agent %q, error %v", cfg.DefaultAgent, err)
	}
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(data), "sweep_minutes") || !strings.Contains(string(data), `default_agent = "codex"`) {
		t.Fatalf("saved config: %s, error %v", data, err)
	}
}

func TestFailedSaveLeavesConfigDirectoryIntact(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := config.Save(path, config.Config{}); err == nil {
		t.Fatal("expected save to fail when the destination is a directory")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "config.toml" || !entries[0].IsDir() {
		t.Fatalf("unexpected directory contents after failed save: %v", entries)
	}
}

func TestAddAndRemoveSector(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.toml")
	dirA := filepath.Join(tmp, "proj-a")
	dirB := filepath.Join(tmp, "proj-b")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := config.Save(cfgPath, config.Config{DefaultAgent: "claude", Agents: config.DefaultAgents()}); err != nil {
		t.Fatal(err)
	}

	cfg, sec, err := config.AddSector(cfgPath, dirA, "")
	if err != nil {
		t.Fatalf("AddSector A: %v", err)
	}
	if sec.Name != "proj-a" || len(cfg.Sectors) != 1 {
		t.Fatalf("unexpected sector A: %+v", sec)
	}

	cfg, sec, err = config.AddSector(cfgPath, dirB, "custom-b")
	if err != nil {
		t.Fatalf("AddSector B: %v", err)
	}
	if sec.Name != "custom-b" || len(cfg.Sectors) != 2 {
		t.Fatalf("unexpected sector B: %+v", sec)
	}

	// Duplicate path should fail
	if _, _, err := config.AddSector(cfgPath, dirA, "dup"); err == nil {
		t.Fatalf("expected error on duplicate path")
	}

	// Non-existent path should fail
	if _, _, err := config.AddSector(cfgPath, filepath.Join(tmp, "missing"), ""); err == nil {
		t.Fatalf("expected error on missing path")
	}

	cfg, err = config.RemoveSector(cfgPath, "proj-a")
	if err != nil {
		t.Fatalf("RemoveSector: %v", err)
	}
	if len(cfg.Sectors) != 1 || cfg.Sectors[0].Name != "custom-b" {
		t.Fatalf("unexpected sectors after remove: %+v", cfg.Sectors)
	}
}

func TestPerAgentProxyResolutionAndPersistence(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:9999")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:9999")
	t.Setenv("NO_PROXY", "")

	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.toml")
	if err := config.Save(cfgPath, config.Config{DefaultAgent: "claude", Agents: config.DefaultAgents()}); err != nil {
		t.Fatal(err)
	}

	// Set agy to custom proxy, claude to direct (force unset)
	if _, err := config.SetAgentProxy(cfgPath, "agy", "http://127.0.0.1:7890"); err != nil {
		t.Fatalf("SetAgentProxy agy: %v", err)
	}
	cfg, err := config.SetAgentProxy(cfgPath, "claude", "direct")
	if err != nil {
		t.Fatalf("SetAgentProxy claude: %v", err)
	}

	// agy uses its own proxy + automatic localhost NO_PROXY protection
	setAgy, unsetAgy := cfg.ResolveAgentEnv("agy")
	if setAgy["HTTPS_PROXY"] != "http://127.0.0.1:7890" || setAgy["https_proxy"] != "http://127.0.0.1:7890" {
		t.Fatalf("unexpected agy proxy env: %+v", setAgy)
	}
	if len(unsetAgy) != 0 {
		t.Fatalf("expected no unsets for agy, got %v", unsetAgy)
	}
	if setAgy["NO_PROXY"] == "" {
		t.Fatalf("expected NO_PROXY loopback bypass for agy")
	}

	// claude explicitly clears inherited shell proxy
	setClaude, unsetClaude := cfg.ResolveAgentEnv("claude")
	if setClaude["HTTPS_PROXY"] != "" || len(unsetClaude) == 0 {
		t.Fatalf("expected claude direct unset, set=%+v unset=%v", setClaude, unsetClaude)
	}

	// codex inherits shell proxy
	setCodex, _ := cfg.ResolveAgentEnv("codex")
	if setCodex["HTTPS_PROXY"] != "http://127.0.0.1:9999" {
		t.Fatalf("expected codex to inherit shell proxy, got %+v", setCodex)
	}
}

func TestAgentResumeCommand(t *testing.T) {
	cfg := config.Config{
		Agents: map[string]string{
			"claude": "claude --model opus",
			"codex":  "codex --no-daemon -m o3",
			"agy":    "agy --effort high",
			"custom": "my-agent --flag",
		},
	}

	cases := []struct {
		agent, id string
		want      string
		wantOK    bool
	}{
		{"claude", "ec33ebf9-0cba-4100-8142-c61503f6c587", "claude --model opus --resume 'ec33ebf9-0cba-4100-8142-c61503f6c587'", true},
		{"codex", "0195f3c8-1234-7000-8000-abcdef012345", "codex --no-daemon -m o3 resume '0195f3c8-1234-7000-8000-abcdef012345'", true},
		{"agy", "844f55b8-a016-4906-8845-9576327f9dfd", "agy --effort high --resume '844f55b8-a016-4906-8845-9576327f9dfd'", true},
		{"claude", "id'with'quote", "claude --model opus --resume 'id'\\''with'\\''quote'", true},
		{"claude", "", "", false},
		{"codex", "   ", "", false},
		{"custom", "some-id", "", false},
	}

	for _, tc := range cases {
		got, ok := cfg.AgentResumeCommand(tc.agent, tc.id)
		if ok != tc.wantOK || got != tc.want {
			t.Errorf("AgentResumeCommand(%q, %q) = (%q, %v), want (%q, %v)", tc.agent, tc.id, got, ok, tc.want, tc.wantOK)
		}
	}
}
