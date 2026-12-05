// Command rexboard runs the interactive whiteboard, resolves board paths, opens Rex panes, and exports PNGs.
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/caelaxie/rexboard/internal/agent"
	"github.com/caelaxie/rexboard/internal/board"
	"github.com/caelaxie/rexboard/internal/render"
	"github.com/caelaxie/rexboard/internal/skill"
	"github.com/caelaxie/rexboard/internal/tui"
)

func main() {
	if err := newApp().Run(context.Background(), os.Args); err != nil {
		fmt.Fprintf(os.Stderr, "rexboard: %v\n", err)
		os.Exit(1)
	}
}

func newApp() *cli.Command {
	app := &cli.Command{
		Name:         "rexboard",
		Version:      buildVersion(),
		Usage:        "A terminal whiteboard shared with a coding agent",
		UsageText:    "rexboard [--agent BLOCK] [FILE]\nrexboard COMMAND [ARGS]",
		ArgValidator: noExtraArgs,
		Arguments:    []cli.Argument{&cli.StringArg{Name: "FILE"}},
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "agent", Local: true, Usage: "Rex `BLOCK` of the agent pane that receives @ prompts"},
		},
		Action: interactive,
		Commands: []*cli.Command{
			{
				Name:      "path",
				Usage:     "Print the default board path for a directory",
				Arguments: []cli.Argument{&cli.StringArg{Name: "DIR"}},
				Action:    printPath,
			},
			{
				Name:      "open",
				Usage:     "Open a board in a Rex split to the right",
				Arguments: []cli.Argument{&cli.StringArg{Name: "FILE"}},
				Action:    open,
			},
			{
				Name:  "export",
				Usage: "Render a board to a light-paper PNG",
				Arguments: []cli.Argument{
					&cli.StringArg{Name: "FILE", Required: true},
					&cli.StringArg{Name: "OUT.png", Required: true},
				},
				Action: export,
			},
			{
				Name:   "guide",
				Usage:  "Print how a coding agent reads and edits the board",
				Action: guide,
			},
			{
				Name:  "skill",
				Usage: "Install or remove the rexboard skill for coding agents",
				Commands: []*cli.Command{
					{
						Name:   "install",
						Usage:  "Install the rexboard skill",
						Flags:  []cli.Flag{&cli.BoolFlag{Name: "force", Usage: "replace a SKILL.md that rexboard did not install"}},
						Action: skillAction,
					},
					{
						Name:   "uninstall",
						Usage:  "Remove the rexboard skill",
						Action: skillAction,
					},
				},
			},
		},
	}
	setUsageErrors(app)
	return app
}

func buildVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}

// setUsageErrors makes a usage error one line with a help hint, instead of
// urfave/cli's message plus full help. OnUsageError is not inherited, so every
// command needs it.
func setUsageErrors(cmd *cli.Command) {
	cmd.OnUsageError = func(_ context.Context, cmd *cli.Command, err error, _ bool) error {
		return withHelpHint(cmd, err)
	}
	for _, sub := range cmd.Commands {
		setUsageErrors(sub)
	}
}

func withHelpHint(cmd *cli.Command, err error) error {
	return fmt.Errorf("%w, see %q", err, cmd.FullName()+" --help")
}

// noExtraArgs is inherited by every subcommand. urfave/cli leaves surplus
// positional arguments in cmd.Args() instead of rejecting them.
func noExtraArgs(_ context.Context, cmd *cli.Command) error {
	if cmd.NArg() <= len(cmd.Arguments) {
		return nil
	}
	return withHelpHint(cmd, fmt.Errorf("unexpected argument %q", cmd.Args().Get(len(cmd.Arguments))))
}

func interactive(_ context.Context, cmd *cli.Command) error {
	absPath, err := board.ResolvePath(cmd.StringArg("FILE"))
	if err != nil {
		return err
	}
	return tui.Run(absPath, cmd.String("agent"))
}

func printPath(_ context.Context, cmd *cli.Command) error {
	dir := cmd.StringArg("DIR")
	if dir == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		dir = cwd
	}
	p, err := board.DefaultPath(dir)
	if err != nil {
		return err
	}
	fmt.Fprintln(cmd.Root().Writer, p)
	return nil
}

func open(_ context.Context, cmd *cli.Command) error {
	absPath, err := board.ResolvePath(cmd.StringArg("FILE"))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		return err
	}
	selfExe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := agent.OpenBoardInRex(absPath, selfExe); err != nil {
		return err
	}
	fmt.Fprintln(cmd.Root().Writer, absPath)
	return nil
}

func export(_ context.Context, cmd *cli.Command) error {
	inPath := cmd.StringArg("FILE")
	data, err := os.ReadFile(inPath)
	if err != nil {
		return err
	}
	b, err := board.Parse(data)
	if err != nil {
		return fmt.Errorf("parse %s: %w", inPath, err)
	}
	return render.ExportPNG(b, cmd.StringArg("OUT.png"))
}

func guide(_ context.Context, cmd *cli.Command) error {
	fmt.Fprint(cmd.Root().Writer, agent.Guide())
	return nil
}

func skillAction(_ context.Context, cmd *cli.Command) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dirs := skill.Dirs(home, os.Getenv)
	install := cmd.Name == "install"
	var report []string
	if install {
		report = skill.Install(dirs, cmd.Bool("force"))
	} else {
		report = skill.Uninstall(dirs)
	}
	incomplete := false
	for _, line := range report {
		fmt.Fprintln(cmd.Root().Writer, line)
		if strings.HasPrefix(line, "failed: ") || (install && strings.HasPrefix(line, "skipped: ")) {
			incomplete = true
		}
	}
	if incomplete {
		return fmt.Errorf("skill %s did not finish", cmd.Name)
	}
	return nil
}
