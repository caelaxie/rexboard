// Default board file path resolution from git repository and worktree state.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func DefaultBoardPath(dir string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", fmt.Errorf("cannot determine home directory: %w", err)
	}
	return defaultBoardPathWithHome(dir, home)
}

func defaultBoardPathWithHome(dir, home string) (string, error) {
	if dir == "" {
		var err error
		dir, err = os.Getwd()
		if err != nil {
			return "", err
		}
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}

	commonDir, errCommon := gitRevParse(absDir, "--path-format=absolute", "--git-common-dir")
	topLevel, errTop := gitRevParse(absDir, "--path-format=absolute", "--show-toplevel")
	if errCommon == nil && errTop == nil && commonDir != "" && topLevel != "" {
		repoRoot := filepath.Dir(commonDir)
		if filepath.Base(commonDir) != ".git" {
			repoRoot = strings.TrimSuffix(commonDir, ".git")
		}
		repo := cleanBase(repoRoot)
		worktree := cleanBase(topLevel)
		return filepath.Join(home, ".rexade", "boards", repo, worktree+".excalidraw"), nil
	}

	base := cleanBase(absDir)
	return filepath.Join(home, ".rexade", "boards", "scratch", base+".excalidraw"), nil
}

func ResolveBoardPath(fileArg string) (string, error) {
	if fileArg == "" {
		return DefaultBoardPath("")
	}
	if strings.HasPrefix(fileArg, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			fileArg = filepath.Join(home, fileArg[2:])
		}
	}
	return filepath.Abs(fileArg)
}

func gitRevParse(dir string, args ...string) (string, error) {
	cmdArgs := append([]string{"-C", dir, "rev-parse"}, args...)
	cmd := exec.Command("git", cmdArgs...)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	s := strings.TrimSpace(string(out))
	return filepath.Clean(s), nil
}

func cleanBase(p string) string {
	b := filepath.Base(filepath.Clean(p))
	if b == "." || b == string(filepath.Separator) || b == "" {
		return "root"
	}
	return b
}
