package tui

import (
	"os"
	"path/filepath"
	"runtime"

	"strings"
	"time"

	"github.com/git-pkgs/gitignore"
)

// Only one Bubble Tea command advances a scan at a time. Opening another picker
// gets a fresh scan, so a late batch cannot change the new picker's results.
type directoryScan struct {
	home, moduleCache string
	queue             []scanDirectory
}
type scanDirectory struct {
	rel   string
	repo  string
	rules *gitignore.Matcher
}
type directoryBatch struct {
	scan  *directoryScan
	paths []string
	done  bool
	err   error
}

func (s *directoryScan) next() directoryBatch {
	batch := directoryBatch{scan: s}
	deadline := time.Now().Add(25 * time.Millisecond)
	for len(s.queue) > 0 {
		dir := s.queue[0]
		s.queue[0] = scanDirectory{}
		s.queue = s.queue[1:]
		if err := s.read(dir, &batch.paths); err != nil && dir.rel == "" {
			batch.err = err
			break
		}
		if len(batch.paths) >= 512 || time.Now().After(deadline) {
			break
		}
	}
	batch.done = len(s.queue) == 0
	return batch
}

func (s *directoryScan) read(dir scanDirectory, paths *[]string) error {
	if dir.rel == "" {
		s.moduleCache = goModuleCache(s.home)
	}
	abs := filepath.Join(s.home, dir.rel)
	entries, err := os.ReadDir(abs)
	if err != nil {
		return err
	}
	// Read rules on descent, before enqueuing that directory's children.
	// A linked worktree has a .git file, while an ordinary checkout has a directory.
	var hasIgnore bool
	for _, entry := range entries {
		switch entry.Name() {
		case ".git":
			if entry.IsDir() || entry.Type().IsRegular() {
				dir.repo = abs
				dir.rules = gitignore.New("")
				if entry.IsDir() {
					addIgnoreFile(dir.rules, filepath.Join(abs, ".git", "info", "exclude"), "")
				}
			}
		case ".gitignore":
			hasIgnore = entry.Type().IsRegular()
		}
	}
	var domain string
	if dir.rules != nil {
		if dir.repo != abs {
			domain, _ = filepath.Rel(dir.repo, abs)
		}
		if hasIgnore {
			addIgnoreFile(dir.rules, filepath.Join(abs, ".gitignore"), filepath.ToSlash(domain))
		}
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || strings.HasPrefix(name, ".") || name == "node_modules" {
			continue
		}
		if dir.rel == "" && runtime.GOOS == "darwin" && name == "Library" {
			continue
		}
		if filepath.Join(abs, name) == s.moduleCache || (dir.rules != nil && dir.rules.MatchPath(filepath.ToSlash(filepath.Join(domain, name)), true)) {
			continue
		}
		rel := filepath.Join(dir.rel, name)
		*paths = append(*paths, rel)
		s.queue = append(s.queue, scanDirectory{rel: rel, repo: dir.repo, rules: dir.rules})
	}
	return nil
}

func addIgnoreFile(rules *gitignore.Matcher, path, domain string) {
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
		rules.AddFromFile(path, domain)
	}
}

// Mirror Go's environment precedence, including settings saved by go env -w.
// Directory discovery also works on machines without a Go toolchain.
func goModuleCache(home string) string {
	envFile := os.Getenv("GOENV")
	if envFile == "" {
		if configDir, err := os.UserConfigDir(); err == nil {
			envFile = filepath.Join(configDir, "go", "env")
		}
	}
	saved := map[string]string{}
	if envFile != "" && envFile != "off" {
		if data, err := os.ReadFile(envFile); err == nil {
			for line := range strings.SplitSeq(string(data), "\n") {
				key, value, _ := strings.Cut(line, "=")
				saved[key] = strings.TrimSuffix(value, "\r")
			}
		}
	}
	setting := func(key string) string {
		if value := os.Getenv(key); value != "" {
			return value
		}
		return saved[key]
	}
	if cache := setting("GOMODCACHE"); cache != "" {
		return filepath.Clean(cache)
	}
	if paths := filepath.SplitList(setting("GOPATH")); len(paths) > 0 && paths[0] != "" {
		return filepath.Join(paths[0], "pkg", "mod")
	}
	return filepath.Join(home, "go", "pkg", "mod")
}
