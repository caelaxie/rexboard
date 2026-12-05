// Behavior tests for default board path computation in repos, linked worktrees, and non-git directories.
package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDefaultPathForRepoLinkedWorktreeAndOutsideGit(t *testing.T) {
	root := t.TempDir()
	fakeHome := filepath.Join(root, "home")

	// 1. Outside git.
	scratchDir := filepath.Join(root, "outside", "notes-dir")
	if err := os.MkdirAll(scratchDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	gotOutside, err := defaultBoardPathWithHome(scratchDir, fakeHome)
	if err != nil {
		t.Fatalf("defaultBoardPathWithHome outside git: %v", err)
	}
	wantOutside := filepath.Join(fakeHome, ".rexade", "boards", "scratch", "notes-dir.excalidraw")
	if gotOutside != wantOutside {
		t.Fatalf("outside git path = %q, want %q", gotOutside, wantOutside)
	}

	// 2. Normal git repository (and nested directory inside it).
	repoDir := filepath.Join(root, "my-service")
	if err := os.MkdirAll(filepath.Join(repoDir, "cmd", "api"), 0o755); err != nil {
		t.Fatalf("MkdirAll repo: %v", err)
	}
	runGit(t, repoDir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	runGit(t, repoDir, "add", "README.md")
	runGit(t, repoDir, "commit", "-m", "init")

	gotRepo, err := defaultBoardPathWithHome(filepath.Join(repoDir, "cmd", "api"), fakeHome)
	if err != nil {
		t.Fatalf("defaultBoardPathWithHome repo: %v", err)
	}
	wantRepo := filepath.Join(fakeHome, ".rexade", "boards", "my-service", "my-service.excalidraw")
	if gotRepo != wantRepo {
		t.Fatalf("repo path = %q, want %q", gotRepo, wantRepo)
	}

	// 3. Linked git worktree.
	wtDir := filepath.Join(root, "worktrees", "fix-auth")
	runGit(t, repoDir, "worktree", "add", "-b", "rexade/fix-auth", wtDir)

	gotWT, err := defaultBoardPathWithHome(wtDir, fakeHome)
	if err != nil {
		t.Fatalf("defaultBoardPathWithHome worktree: %v", err)
	}
	wantWT := filepath.Join(fakeHome, ".rexade", "boards", "my-service", "fix-auth.excalidraw")
	if gotWT != wantWT {
		t.Fatalf("worktree path = %q, want %q", gotWT, wantWT)
	}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmdArgs := append([]string{"-C", dir}, args...)
	cmd := exec.Command("git", cmdArgs...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
}
