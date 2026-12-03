package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/qixuan/atc/internal/config"
)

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

	if err := config.Save(cfgPath, config.Config{SweepMinutes: 20, DetachKey: `C-\`, DefaultAgent: "claude", Agents: config.DefaultAgents()}); err != nil {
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
	if err := config.Save(cfgPath, config.Config{SweepMinutes: 20, DetachKey: `C-\`, DefaultAgent: "claude", Agents: config.DefaultAgents()}); err != nil {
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
