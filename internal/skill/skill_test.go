package skill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func noEnv(string) string { return "" }

func TestDirsAddsClaudeOnlyWhenClaudeIsSetUp(t *testing.T) {
	home := t.TempDir()
	if got := Dirs(home, noEnv); len(got) != 1 || got[0] != filepath.Join(home, ".agents", "skills", "rexboard") {
		t.Fatalf("without ~/.claude, want only the shared dir, got %v", got)
	}
	if err := os.Mkdir(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := Dirs(home, noEnv); len(got) != 2 || got[1] != filepath.Join(home, ".claude", "skills", "rexboard") {
		t.Fatalf("with ~/.claude, want the Claude dir too, got %v", got)
	}
	custom := t.TempDir()
	env := func(k string) string {
		if k == "CLAUDE_CONFIG_DIR" {
			return custom
		}
		return ""
	}
	if got := Dirs(home, env); got[len(got)-1] != filepath.Join(custom, "skills", "rexboard") {
		t.Fatalf("CLAUDE_CONFIG_DIR should win, got %v", got)
	}
}

func TestDirsAddsAntigravityOnlyWhenGeminiIsSetUp(t *testing.T) {
	home := t.TempDir()
	if got := Dirs(home, noEnv); len(got) != 1 {
		t.Fatalf("without ~/.gemini, want only the shared dir, got %v", got)
	}
	if err := os.Mkdir(filepath.Join(home, ".gemini"), 0o755); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, ".gemini", "config", "skills", "rexboard")
	if got := Dirs(home, noEnv); len(got) != 2 || got[1] != want {
		t.Fatalf("with ~/.gemini, want %s too, got %v", want, got)
	}
}

func TestInstallIsIdempotentAndUninstallRemovesOnlyItsOwnFiles(t *testing.T) {
	ours := filepath.Join(t.TempDir(), "rexboard")
	report := strings.Join(Install([]string{ours}, false), "\n")
	if !strings.HasPrefix(report, "installed: ") {
		t.Fatalf("first install: %s", report)
	}
	data, err := os.ReadFile(filepath.Join(ours, "SKILL.md"))
	if err != nil || !strings.Contains(string(data), "rexboard guide") || !strings.HasPrefix(string(data), "---\nname: rexboard\n") {
		t.Fatalf("installed skill is wrong: %q, %v", data, err)
	}
	if report := Install([]string{ours}, false); !strings.HasPrefix(report[0], "up to date: ") {
		t.Fatalf("second install should be a no-op, got %v", report)
	}

	foreign := filepath.Join(t.TempDir(), "rexboard")
	if err := os.MkdirAll(foreign, 0o755); err != nil {
		t.Fatal(err)
	}
	handWritten := "---\nname: rexboard\n---\nmy own notes\n"
	if err := os.WriteFile(filepath.Join(foreign, "SKILL.md"), []byte(handWritten), 0o644); err != nil {
		t.Fatal(err)
	}
	if report := Install([]string{foreign}, false); !strings.HasPrefix(report[0], "skipped: ") {
		t.Fatalf("install must not replace a foreign skill without --force, got %v", report)
	}
	if report := Uninstall([]string{foreign}); !strings.HasPrefix(report[0], "skipped: ") {
		t.Fatalf("uninstall must leave a foreign skill alone, got %v", report)
	}
	if data, _ := os.ReadFile(filepath.Join(foreign, "SKILL.md")); string(data) != handWritten {
		t.Fatalf("foreign skill changed: %q", data)
	}
	if report := Install([]string{foreign}, true); !strings.HasPrefix(report[0], "installed: ") {
		t.Fatalf("--force should replace a foreign skill, got %v", report)
	}

	if report := Uninstall([]string{ours}); !strings.HasPrefix(report[0], "removed: ") {
		t.Fatalf("uninstall: %v", report)
	}
	if _, err := os.Stat(ours); !os.IsNotExist(err) {
		t.Fatalf("empty skill dir should be gone, stat err %v", err)
	}
	if report := Uninstall([]string{ours}); !strings.HasPrefix(report[0], "not installed: ") {
		t.Fatalf("second uninstall should be a no-op, got %v", report)
	}
}
