package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	"github.com/qixuan/atc/internal/atomicfile"
)

type Sector struct {
	Name string `toml:"name"`
	Path string `toml:"path"`
}

type Config struct {
	DefaultAgent string                       `toml:"default_agent"`
	Proxy        string                       `toml:"proxy,omitempty"`
	Agents       map[string]string            `toml:"agents"`
	AgentProxy   map[string]string            `toml:"agent_proxy,omitempty"`
	AgentEnv     map[string]map[string]string `toml:"agent_env,omitempty"`
	Sectors      []Sector                     `toml:"sectors"`
}

func DefaultAgents() map[string]string {
	return map[string]string{
		"claude": "claude",
		"codex":  "codex --no-daemon",
		"agy":    "agy",
	}
}

func ConfigPath() string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "atc", "config.toml")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "atc", "config.toml")
}

func StateDir() string {
	if xdg := os.Getenv("XDG_STATE_HOME"); xdg != "" {
		return filepath.Join(xdg, "atc", "zmx-sessions")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "atc", "zmx-sessions")
}

func ExpandPath(p string) string {
	if p == "~" {
		home, _ := os.UserHomeDir()
		return home
	}
	if strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, p[2:])
	}
	return p
}

func DefaultConfig() Config {
	home, _ := os.UserHomeDir()
	var sectors []Sector

	// Seed sensible initial sectors based on existing local dirs.
	candidates := []Sector{
		{Name: "atc", Path: filepath.Join(home, "projects", "atc")},
		{Name: "knowledges", Path: filepath.Join(home, "Documents", "knowledges")},
	}
	for _, c := range candidates {
		if info, err := os.Stat(c.Path); err == nil && info.IsDir() {
			sectors = append(sectors, c)
		}
	}
	if len(sectors) == 0 {
		cwd, _ := os.Getwd()
		sectors = append(sectors, Sector{
			Name: filepath.Base(cwd),
			Path: cwd,
		})
	}

	return Config{
		DefaultAgent: "claude",
		Agents:       DefaultAgents(),
		Sectors:      sectors,
	}
}

func lockConfig(path string) (*os.File, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return atomicfile.LockDir(dir)
}

func EnsureAndLoad() (Config, string, error) {
	path := ConfigPath()
	if _, err := os.Stat(path); os.IsNotExist(err) {
		lock, err := lockConfig(path)
		if err != nil {
			return Config{}, path, err
		}
		defer lock.Close()
		if _, err := os.Stat(path); os.IsNotExist(err) {
			cfg := DefaultConfig()
			if err := WriteStarter(path, cfg); err != nil {
				return cfg, path, fmt.Errorf("create starter config: %w", err)
			}
			return cfg.normalize(), path, nil
		}
	}
	cfg, err := LoadFrom(path)
	return cfg, path, err
}

func LoadFrom(path string) (Config, error) {
	var cfg Config
	if _, err := toml.DecodeFile(path, &cfg); err != nil {
		return cfg, fmt.Errorf("parse %s: %w", path, err)
	}
	return cfg.normalize(), nil
}

func (c Config) normalize() Config {
	if strings.TrimSpace(c.DefaultAgent) == "" {
		c.DefaultAgent = "claude"
	}
	if c.Agents == nil {
		c.Agents = DefaultAgents()
	} else {
		for k, v := range DefaultAgents() {
			if _, ok := c.Agents[k]; !ok {
				c.Agents[k] = v
			}
		}
	}
	for i := range c.Sectors {
		c.Sectors[i].Path = ExpandPath(c.Sectors[i].Path)
		if strings.TrimSpace(c.Sectors[i].Name) == "" {
			c.Sectors[i].Name = filepath.Base(c.Sectors[i].Path)
		}
	}
	return c
}

func (c Config) AgentCommand(agent string) string {
	if cmd, ok := c.Agents[agent]; ok && strings.TrimSpace(cmd) != "" {
		return cmd
	}
	return agent
}

// AgentResumeCommand builds the shell command to resume an existing agent
// conversation by ID while preserving any configured extra arguments.
func (c Config) AgentResumeCommand(agent, agentSessionID string) (string, bool) {
	id := strings.TrimSpace(agentSessionID)
	if id == "" {
		return "", false
	}
	base := strings.TrimSpace(c.AgentCommand(agent))
	if base == "" {
		return "", false
	}
	quoted := shellQuote(id)
	switch strings.ToLower(strings.TrimSpace(agent)) {
	case "claude", "agy":
		return base + " --resume " + quoted, true
	case "codex":
		return base + " resume " + quoted, true
	default:
		return "", false
	}
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

var proxyEnvKeys = []string{
	"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY",
	"http_proxy", "https_proxy", "all_proxy",
}

// ResolveAgentEnv computes environment variables to set and unset for a specific agent.
// Precedence (lowest to highest):
//  1. Inherited proxy env from the parent shell where `atc` was launched
//  2. Global `proxy` in config.toml
//  3. Per-agent `agent_proxy.<agent>` (explicit "" forces direct / unsets proxies)
//  4. Per-agent `agent_env.<agent>` custom key-values
//
// When any proxy is active, localhost/127.0.0.1 is ensured in NO_PROXY so local servers stay unaffected.
func (c Config) ResolveAgentEnv(agent string) (set map[string]string, unset []string) {
	set = make(map[string]string)

	// 1. Inherit parent shell proxy env vars for the agent session.
	for _, k := range append(proxyEnvKeys, "NO_PROXY", "no_proxy") {
		if v := os.Getenv(k); v != "" {
			set[k] = v
		}
	}

	applyProxy := func(url string) {
		for _, k := range proxyEnvKeys {
			set[k] = url
		}
	}
	clearProxy := func() {
		for _, k := range proxyEnvKeys {
			delete(set, k)
		}
		unset = append([]string(nil), proxyEnvKeys...)
	}

	// 2. Global proxy
	if p := strings.TrimSpace(c.Proxy); p != "" {
		applyProxy(p)
	}

	// 3. Per-agent proxy override
	if c.AgentProxy != nil {
		if p, exists := c.AgentProxy[agent]; exists {
			p = strings.TrimSpace(p)
			if p == "" || strings.EqualFold(p, "direct") || strings.EqualFold(p, "none") {
				clearProxy()
			} else {
				unset = nil
				applyProxy(p)
			}
		}
	}

	// Ensure IPv4 & IPv6 loopback stay bypassed whenever a proxy is active.
	if set["HTTP_PROXY"] != "" || set["HTTPS_PROXY"] != "" || set["ALL_PROXY"] != "" {
		np := set["NO_PROXY"]
		if np == "" {
			np = set["no_proxy"]
		}
		for _, host := range []string{"localhost", "127.0.0.1", "::1"} {
			if !strings.Contains(np, host) {
				if np != "" {
					np += ","
				}
				np += host
			}
		}
		set["NO_PROXY"] = np
		set["no_proxy"] = np
	}

	// 4. Per-agent custom env overrides
	if c.AgentEnv != nil {
		for k, v := range c.AgentEnv[agent] {
			set[k] = v
		}
	}

	return set, unset
}

func SetAgentProxy(cfgPath, agent, proxyVal string) (Config, error) {
	lock, err := lockConfig(cfgPath)
	if err != nil {
		return Config{}, err
	}
	defer lock.Close()
	cfg, err := LoadFrom(cfgPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			cfg = DefaultConfig()
		} else {
			return cfg, err
		}
	}
	agent = strings.ToLower(strings.TrimSpace(agent))
	if agent == "" {
		return cfg, fmt.Errorf("agent name is required (claude, codex, agy)")
	}
	if cfg.AgentProxy == nil {
		cfg.AgentProxy = make(map[string]string)
	}
	v := strings.TrimSpace(proxyVal)
	switch strings.ToLower(v) {
	case "clear", "unset":
		delete(cfg.AgentProxy, agent)
	case "direct", "none", "off":
		cfg.AgentProxy[agent] = ""
	default:
		cfg.AgentProxy[agent] = v
	}
	if err := Save(cfgPath, cfg); err != nil {
		return cfg, err
	}
	return cfg.normalize(), nil
}

func Save(path string, cfg Config) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("# ATC (Agent Traffic Control) configuration\n")
	b.WriteString("# Sectors keep the exact fixed order listed below.\n\n")
	fmt.Fprintf(&b, "default_agent = %q\n", cfg.DefaultAgent)
	if strings.TrimSpace(cfg.Proxy) != "" {
		fmt.Fprintf(&b, "proxy = %q\n", cfg.Proxy)
	}
	b.WriteString("\n[agents]\n")
	for _, k := range []string{"claude", "codex", "agy"} {
		fmt.Fprintf(&b, "%s = %q\n", k, cfg.AgentCommand(k))
	}
	var extraAgents []string
	for k := range cfg.Agents {
		if k != "claude" && k != "codex" && k != "agy" {
			extraAgents = append(extraAgents, k)
		}
	}
	sort.Strings(extraAgents)
	for _, k := range extraAgents {
		fmt.Fprintf(&b, "%s = %q\n", k, cfg.Agents[k])
	}

	if len(cfg.AgentProxy) > 0 {
		b.WriteString("\n[agent_proxy]\n")
		var keys []string
		for k := range cfg.AgentProxy {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "%s = %q\n", k, cfg.AgentProxy[k])
		}
	} else {
		b.WriteString("\n# Per-agent proxy overrides (use \"\" to force direct)\n")
		b.WriteString("# [agent_proxy]\n")
		b.WriteString("# agy = \"http://127.0.0.1:7890\"\n")
		b.WriteString("# codex = \"http://127.0.0.1:7890\"\n")
		b.WriteString("# claude = \"\"\n")
	}

	if len(cfg.AgentEnv) > 0 {
		var agents []string
		for a := range cfg.AgentEnv {
			agents = append(agents, a)
		}
		sort.Strings(agents)
		for _, a := range agents {
			envMap := cfg.AgentEnv[a]
			if len(envMap) == 0 {
				continue
			}
			fmt.Fprintf(&b, "\n[agent_env.%s]\n", a)
			var ek []string
			for k := range envMap {
				ek = append(ek, k)
			}
			sort.Strings(ek)
			for _, k := range ek {
				fmt.Fprintf(&b, "%s = %q\n", k, envMap[k])
			}
		}
	}

	for _, sector := range cfg.Sectors {
		if !utf8.ValidString(sector.Name) || !utf8.ValidString(sector.Path) {
			return errors.New("workspace names and paths must be valid UTF-8 for config.toml")
		}
		b.WriteString("\n[[sectors]]\n")
		if err := toml.NewEncoder(&b).Encode(sector); err != nil {
			return err
		}
	}
	return atomicfile.Write(path, []byte(b.String()), 0o644)
}

func WriteStarter(path string, cfg Config) error {
	return Save(path, cfg)
}

// ResolveWorkspaceDir returns the exact existing directory used for validation and registration.
func ResolveWorkspaceDir(path string) (string, error) {
	if path == "" {
		return "", errors.New("workspace path is empty")
	}
	abs, err := filepath.Abs(ExpandPath(path))
	if err != nil {
		return "", fmt.Errorf("invalid path: %w", err)
	}
	info, err := os.Stat(abs)
	if os.IsNotExist(err) {
		return "", fmt.Errorf("path not found: %s", abs)
	}
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("not a directory: %s", abs)
	}
	return abs, nil
}

// AddSector validates dirPath, appends a new sector to config at cfgPath, and persists atomically.
func AddSector(cfgPath, dirPath, alias string) (Config, Sector, error) {
	lock, err := lockConfig(cfgPath)
	if err != nil {
		return Config{}, Sector{}, err
	}
	defer lock.Close()
	cfg, err := LoadFrom(cfgPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			cfg = DefaultConfig()
		} else {
			return cfg, Sector{}, err
		}
	}
	absPath, err := ResolveWorkspaceDir(dirPath)
	if err != nil {
		return cfg, Sector{}, err
	}

	names := make(map[string]bool, len(cfg.Sectors))
	for _, s := range cfg.Sectors {
		if filepath.Clean(s.Path) == absPath {
			return cfg, Sector{}, fmt.Errorf("path already registered as %q", s.Name)
		}
		names[s.Name] = true
	}
	name := strings.TrimSpace(alias)
	if name == "" {
		name = filepath.Base(absPath)
		for parent := filepath.Dir(absPath); names[name] && name != absPath; parent = filepath.Dir(parent) {
			name = filepath.Join(filepath.Base(parent), name)
		}
	}
	if names[name] {
		return cfg, Sector{}, fmt.Errorf("sector %q already exists", name)
	}

	sec := Sector{Name: name, Path: absPath}
	cfg.Sectors = append(cfg.Sectors, sec)
	if err := Save(cfgPath, cfg); err != nil {
		return cfg, Sector{}, err
	}
	return cfg.normalize(), sec, nil
}

// RemoveSector removes a sector by name from config at cfgPath and persists atomically.
func RemoveSector(cfgPath, name string) (Config, error) {
	return removeSector(cfgPath, name, nil)
}

// RemoveRegisteredSector checks the registration again while holding the write lock.
func RemoveRegisteredSector(cfgPath string, expected Sector) (Config, error) {
	return removeSector(cfgPath, expected.Name, &expected)
}

func removeSector(cfgPath, name string, expected *Sector) (Config, error) {
	lock, err := lockConfig(cfgPath)
	if err != nil {
		return Config{}, err
	}
	defer lock.Close()
	cfg, err := LoadFrom(cfgPath)
	if err != nil {
		return cfg, err
	}
	idx := -1
	for i, s := range cfg.Sectors {
		if s.Name == name {
			idx = i
			break
		}
	}
	if expected != nil && (idx < 0 || cfg.Sectors[idx] != *expected) {
		return cfg, fmt.Errorf("workspace %q was changed or removed", name)
	}
	if idx < 0 {
		return cfg, fmt.Errorf("sector %q not found", name)
	}
	updated := cfg
	updated.Sectors = slices.Delete(slices.Clone(cfg.Sectors), idx, idx+1)
	if err := Save(cfgPath, updated); err != nil {
		return cfg, err
	}
	return updated.normalize(), nil
}
