// Package skill installs and removes the rexboard skill in the directories coding agents read.
package skill

import (
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

//go:embed SKILL.md
var content string

const marker = `Installed by "rexboard skill install"`

// Dirs returns the skill directories to manage: the shared ~/.agents/skills
// that most agents read, plus the global dirs of agents that do not read it,
// each only when that agent is set up on this machine. Claude Code reads
// $CLAUDE_CONFIG_DIR/skills. The Antigravity App, CLI, and IDE all read
// ~/.gemini/config/skills.
func Dirs(home string, getenv func(string) string) []string {
	dirs := []string{filepath.Join(home, ".agents", "skills", "rexboard")}
	claude := getenv("CLAUDE_CONFIG_DIR")
	if claude == "" {
		claude = filepath.Join(home, ".claude")
	}
	if isDir(claude) {
		dirs = append(dirs, filepath.Join(claude, "skills", "rexboard"))
	}
	if gemini := filepath.Join(home, ".gemini"); isDir(gemini) {
		dirs = append(dirs, filepath.Join(gemini, "config", "skills", "rexboard"))
	}
	return dirs
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// Install writes SKILL.md into each dir. A SKILL.md that rexboard did not
// install is left alone unless force is set.
func Install(dirs []string, force bool) []string {
	var report []string
	for _, dir := range dirs {
		path := filepath.Join(dir, "SKILL.md")
		existing, err := os.ReadFile(path)
		switch {
		case err == nil && string(existing) == content:
			report = append(report, "up to date: "+path)
			continue
		case err == nil && !strings.Contains(string(existing), marker) && !force:
			report = append(report, "skipped: "+path+" was not installed by rexboard (use --force to replace it)")
			continue
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			report = append(report, fmt.Sprintf("failed: %s: %v", path, err))
			continue
		}
		if err := writeFile(path, content); err != nil {
			report = append(report, fmt.Sprintf("failed: %s: %v", path, err))
			continue
		}
		report = append(report, "installed: "+path)
	}
	return report
}

// Uninstall removes SKILL.md from each dir only if rexboard installed it.
func Uninstall(dirs []string) []string {
	var report []string
	for _, dir := range dirs {
		path := filepath.Join(dir, "SKILL.md")
		existing, err := os.ReadFile(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			report = append(report, "not installed: "+path)
			continue
		case err != nil:
			report = append(report, fmt.Sprintf("failed: %s: %v", path, err))
			continue
		case !strings.Contains(string(existing), marker):
			report = append(report, "skipped: "+path+" was not installed by rexboard")
			continue
		}
		if err := os.Remove(path); err != nil {
			report = append(report, fmt.Sprintf("failed: %s: %v", path, err))
			continue
		}
		_ = os.Remove(dir) // only succeeds when nothing else is in the directory
		report = append(report, "removed: "+path)
	}
	return report
}

func writeFile(path, data string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".SKILL.md-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
