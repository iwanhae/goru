//go:build windows

package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

func shellExecutables(id string) []string {
	switch id {
	case "bash":
		return windowsBashExecutables()
	case "sh":
		return lookPaths("sh", "sh.exe")
	case "powershell":
		return lookPaths("pwsh", "powershell", "powershell.exe")
	case "cmd":
		return lookPaths("cmd.exe", "cmd")
	}
	return nil
}

func lookPaths(names ...string) []string {
	var paths []string
	for _, name := range names {
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		paths = appendUniquePath(paths, path)
	}
	return paths
}

func windowsBashExecutables() []string {
	var paths []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		dir = strings.Trim(strings.TrimSpace(dir), `"`)
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, "bash.exe")
		if isWSLBashPath(candidate) {
			continue
		}
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() {
			continue
		}
		paths = appendUniquePath(paths, candidate)
	}
	return paths
}

func isWSLBashPath(path string) bool {
	clean := filepath.Clean(path)
	if sysRoot := os.Getenv("SystemRoot"); sysRoot != "" {
		forbidden := filepath.Clean(filepath.Join(sysRoot, "System32", "bash.exe"))
		if strings.EqualFold(clean, forbidden) {
			return true
		}
	}
	return strings.EqualFold(filepath.Base(filepath.Dir(clean)), "WindowsApps")
}

func platformShellRecipes() []shellRecipe {
	return []shellRecipe{{
		id:        "cmd",
		args:      cmdArgs,
		hint:      cmdHint,
		configure: configureCmdCommand,
	}}
}

func cmdArgs(command string) []string {
	return []string{"/D", "/S", "/C", command}
}

func configureCmdCommand(cmd *exec.Cmd, exe, command string) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine: syscall.EscapeArg(exe) + ` /D /S /C "` + command + `"`,
	}
}
