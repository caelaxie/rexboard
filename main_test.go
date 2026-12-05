package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/caelaxie/rexboard/internal/agent"
	"github.com/caelaxie/rexboard/internal/board"
)

func run(args ...string) (string, error) {
	var out bytes.Buffer
	app := newApp()
	app.Writer = &out
	err := app.Run(context.Background(), append([]string{"rexboard"}, args...))
	return out.String(), err
}

func TestUsageErrorsAreOneLineWithAHelpHint(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"a", "b"}, `unexpected argument "b", see "rexboard --help"`},
		{[]string{"--nope"}, `flag provided but not defined: -nope, see "rexboard --help"`},
		{[]string{"guide", "x"}, `unexpected argument "x", see "rexboard guide --help"`},
		{[]string{"skill", "frob"}, `unexpected argument "frob", see "rexboard skill --help"`},
		{[]string{"export", "in.excalidraw"}, `Required argument "OUT.png" not set, see "rexboard export --help"`},
	} {
		out, err := run(tc.args...)
		if err == nil || err.Error() != tc.want || out != "" {
			t.Errorf("rexboard %v: got err %v and output %q, want only err %q", tc.args, err, out, tc.want)
		}
	}
}

func TestCommandsPrintToTheAppWriter(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	dir := t.TempDir()
	boardPath, err := board.DefaultPath(dir)
	if err != nil {
		t.Fatal(err)
	}
	skillFile := filepath.Join(home, ".agents", "skills", "rexboard", "SKILL.md")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"path", dir}, boardPath + "\n"},
		{[]string{"guide"}, agent.Guide()},
		{[]string{"skill", "install"}, "installed: " + skillFile + "\n"},
		{[]string{"skill", "uninstall"}, "removed: " + skillFile + "\n"},
	} {
		if out, err := run(tc.args...); err != nil || out != tc.want {
			t.Errorf("rexboard %v: got %q, %v, want %q", tc.args, out, err, tc.want)
		}
	}
}

func TestVersionPrintsBuildVersion(t *testing.T) {
	out, err := run("--version")
	version, ok := strings.CutPrefix(out, "rexboard version ")
	if err != nil || !ok || strings.TrimSpace(version) == "" || strings.Count(out, "\n") != 1 {
		t.Errorf("rexboard --version: got %q, %v", out, err)
	}
}
