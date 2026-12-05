// Command rexboard runs the interactive whiteboard, resolves board paths, opens Rex panes, and exports PNGs.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/caelaxie/rexboard/internal/agent"
	"github.com/caelaxie/rexboard/internal/board"
	"github.com/caelaxie/rexboard/internal/render"
	"github.com/caelaxie/rexboard/internal/skill"
	"github.com/caelaxie/rexboard/internal/tui"
)

const usageText = `Usage:
  rexboard [--agent BLOCK] [FILE]   Open interactive whiteboard
  rexboard path [DIR]               Print default board path for directory
  rexboard open [FILE]              Open board in a Rex split to the right
  rexboard export FILE OUT.png      Render board to a light-paper PNG
  rexboard guide                    Print how a coding agent reads and edits the board
  rexboard skill install [--force]  Install the rexboard skill for coding agents
  rexboard skill uninstall          Remove the rexboard skill
`

func main() {
	if err := runCLI(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "rexboard: %v\n", err)
		os.Exit(1)
	}
}

func runCLI(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "-h", "--help", "help":
			fmt.Print(usageText)
			return nil
		case "path":
			return cmdPath(args[1:])
		case "open":
			return cmdOpen(args[1:])
		case "export":
			return cmdExport(args[1:])
		case "guide":
			return cmdGuide(args[1:])
		case "skill":
			return cmdSkill(args[1:])
		}
	}
	return cmdInteractive(args)
}

func cmdPath(args []string) error {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Println("Usage: rexboard path [DIR]")
		return nil
	}
	if len(args) > 1 {
		return errors.New("usage: rexboard path [DIR]")
	}
	dir := ""
	if len(args) == 1 {
		dir = args[0]
	} else {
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
	fmt.Println(p)
	return nil
}

func cmdOpen(args []string) error {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Println("Usage: rexboard open [FILE]")
		return nil
	}
	if len(args) > 1 {
		return errors.New("usage: rexboard open [FILE]")
	}
	fileArg := ""
	if len(args) == 1 {
		fileArg = args[0]
	}
	absPath, err := board.ResolvePath(fileArg)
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
	fmt.Println(absPath)
	return nil
}

func cmdGuide(args []string) error {
	if len(args) > 0 {
		return errors.New("usage: rexboard guide")
	}
	fmt.Print(agent.Guide())
	return nil
}

func cmdSkill(args []string) error {
	const usage = "usage: rexboard skill install [--force] | rexboard skill uninstall"
	if len(args) == 0 {
		return errors.New(usage)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dirs := skill.Dirs(home, os.Getenv)
	var report []string
	switch {
	case args[0] == "install" && len(args) == 1:
		report = skill.Install(dirs, false)
	case args[0] == "install" && len(args) == 2 && args[1] == "--force":
		report = skill.Install(dirs, true)
	case args[0] == "uninstall" && len(args) == 1:
		report = skill.Uninstall(dirs)
	default:
		return errors.New(usage)
	}
	incomplete := false
	for _, line := range report {
		fmt.Println(line)
		if strings.HasPrefix(line, "failed: ") || (args[0] == "install" && strings.HasPrefix(line, "skipped: ")) {
			incomplete = true
		}
	}
	if incomplete {
		return fmt.Errorf("skill %s did not finish", args[0])
	}
	return nil
}

func cmdExport(args []string) error {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Println("Usage: rexboard export FILE OUT.png")
		return nil
	}
	if len(args) != 2 {
		return errors.New("usage: rexboard export FILE OUT.png")
	}
	inPath, outPath := args[0], args[1]
	data, err := os.ReadFile(inPath)
	if err != nil {
		return err
	}
	b, err := board.Parse(data)
	if err != nil {
		return fmt.Errorf("parse %s: %w", inPath, err)
	}
	return render.ExportPNG(b, outPath)
}

func cmdInteractive(args []string) error {
	var agentBlock string
	var positional []string

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			fmt.Print(usageText)
			return nil
		case arg == "--agent" || arg == "-agent":
			if i+1 >= len(args) {
				return errors.New("--agent requires a BLOCK argument")
			}
			i++
			agentBlock = args[i]
		case strings.HasPrefix(arg, "--agent="):
			agentBlock = strings.TrimPrefix(arg, "--agent=")
		case strings.HasPrefix(arg, "-agent="):
			agentBlock = strings.TrimPrefix(arg, "-agent=")
		case strings.HasPrefix(arg, "-"):
			return fmt.Errorf("unknown flag %q", arg)
		default:
			positional = append(positional, arg)
		}
	}
	if len(positional) > 1 {
		return errors.New("usage: rexboard [--agent BLOCK] [FILE]")
	}

	fileArg := ""
	if len(positional) == 1 {
		fileArg = positional[0]
	}
	absPath, err := board.ResolvePath(fileArg)
	if err != nil {
		return err
	}
	return tui.Run(absPath, agentBlock)
}
