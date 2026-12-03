package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

type Sector struct {
	Name string `toml:"name"`
	Path string `toml:"path"`
}

type Config struct {
	SweepMinutes int                          `toml:"sweep_minutes"`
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
		SweepMinutes: 20,
		DefaultAgent: "claude",
		Agents:       DefaultAgents(),
		Sectors:      sectors,
	}
}

func EnsureAndLoad() (Config, string, error) {
	path := ConfigPath()
	if _, err := os.Stat(path); os.IsNotExist(err) {
		cfg := DefaultConfig()
		if err := WriteStarter(path, cfg); err != nil {
			return cfg, path, fmt.Errorf("create starter config: %w", err)
		}
		return cfg.normalize(), path, nil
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
	if c.SweepMinutes <= 0 {
		c.SweepMinutes = 20
	}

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
	cfg, err := LoadFrom(cfgPath)
	if err != nil {
		if os.IsNotExist(err) {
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
	fmt.Fprintf(&b, "sweep_minutes = %d\n", cfg.SweepMinutes)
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

	for _, s := range cfg.Sectors {
		b.WriteString("\n[[sectors]]\n")
		fmt.Fprintf(&b, "name = %q\n", s.Name)
		fmt.Fprintf(&b, "path = %q\n", s.Path)
	}
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if err := os.WriteFile(tmp, []byte(b.String()), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func WriteStarter(path string, cfg Config) error {
	return Save(path, cfg)
}

// AddSector validates dirPath, appends a new sector to config at cfgPath, and persists atomically.
func AddSector(cfgPath, dirPath, alias string) (Config, Sector, error) {
	cfg, err := LoadFrom(cfgPath)
	if err != nil {
		if os.IsNotExist(err) {
			cfg = DefaultConfig()
		} else {
			return cfg, Sector{}, err
		}
	}
	expanded := ExpandPath(strings.TrimSpace(dirPath))
	absPath, err := filepath.Abs(expanded)
	if err != nil {
		return cfg, Sector{}, fmt.Errorf("invalid path: %w", err)
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return cfg, Sector{}, fmt.Errorf("path not found: %s", absPath)
	}
	if !info.IsDir() {
		return cfg, Sector{}, fmt.Errorf("not a directory: %s", absPath)
	}

	name := strings.TrimSpace(alias)
	if name == "" {
		name = filepath.Base(absPath)
	}
	for _, s := range cfg.Sectors {
		if s.Name == name {
			return cfg, Sector{}, fmt.Errorf("sector %q already exists", name)
		}
		if s.Path == absPath {
			return cfg, Sector{}, fmt.Errorf("path already registered as %q", s.Name)
		}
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
	if idx < 0 {
		return cfg, fmt.Errorf("sector %q not found", name)
	}
	cfg.Sectors = append(cfg.Sectors[:idx], cfg.Sectors[idx+1:]...)
	if err := Save(cfgPath, cfg); err != nil {
		return cfg, err
	}
	return cfg.normalize(), nil
}
