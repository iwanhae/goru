package runner

import (
	"context"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type shellRunner struct {
	info      Info
	exe       string
	args      func(string) []string
	configure func(*exec.Cmd, string, string)
}

func (r *shellRunner) Info() Info {
	return r.info
}

func (r *shellRunner) newCommand(ctx context.Context, command string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, r.exe, r.args(command)...)
	if r.configure != nil {
		r.configure(cmd, r.exe, command)
	}
	return cmd
}

func (r *shellRunner) Run(ctx context.Context, req Request) Outcome {
	return runCommand(ctx, r.newCommand(ctx, req.Command), req)
}

type shellRecipe struct {
	id        string
	args      func(string) []string
	hint      func(string) string
	configure func(*exec.Cmd, string, string)
}

var knownShellIDs = map[string]bool{
	"bash":       true,
	"sh":         true,
	"powershell": true,
	"cmd":        true,
}

func isKnownShellID(id string) bool {
	return knownShellIDs[id]
}

func posixArgs(command string) []string {
	return []string{"-c", command}
}

func posixHint(exe string) string {
	return commandName(exe) + " -c"
}

func powershellArgs(command string) []string {
	return []string{"-NoProfile", "-NonInteractive", "-Command", command}
}

func powershellHint(exe string) string {
	return commandName(exe) + " -NoProfile -NonInteractive -Command"
}

func cmdArgs(command string) []string {
	return []string{"/D", "/S", "/C", command}
}

func cmdHint(exe string) string {
	return filepath.Base(exe) + " /C"
}

func commandName(exe string) string {
	return strings.TrimSuffix(filepath.Base(exe), ".exe")
}

func shellRecipes() []shellRecipe {
	recipes := []shellRecipe{
		{id: "bash", args: posixArgs, hint: posixHint},
		{id: "sh", args: posixArgs, hint: posixHint},
		{id: "powershell", args: powershellArgs, hint: powershellHint},
	}
	return append(recipes, platformShellRecipes()...)
}

func appendUniquePath(paths []string, path string) []string {
	for _, existing := range paths {
		if strings.EqualFold(existing, path) {
			return paths
		}
	}
	return append(paths, path)
}

func Detect() *Catalog {
	var runners []Runner
	for _, recipe := range shellRecipes() {
		for _, exe := range shellExecutables(recipe.id) {
			if !probeShell(exe, recipe) {
				continue
			}
			runners = append(runners, &shellRunner{
				info:      Info{ID: recipe.id, CommandHint: recipe.hint(exe)},
				exe:       exe,
				args:      recipe.args,
				configure: recipe.configure,
			})
			break
		}
	}
	return NewCatalog(runners...)
}

func probeShell(exe string, recipe shellRecipe) bool {
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, recipe.args("exit 0")...)
	if recipe.configure != nil {
		recipe.configure(cmd, exe, "exit 0")
	}
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	return cmd.Run() == nil
}
