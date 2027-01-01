//go:build windows

package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

func bashExecutables() []string {
	return windowsBashExecutables()
}

func shExecutables() []string {
	return lookPathExecutables("sh", "sh.exe")
}

func powerShellExecutables() []string {
	return lookPathExecutables("pwsh", "powershell", "powershell.exe")
}

func cmdExecutables() []string {
	return lookPathExecutables("cmd.exe", "cmd")
}

func cmdConfigure(cmd *exec.Cmd, exe, command string) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine: syscall.EscapeArg(exe) + ` /D /S /C "` + command + `"`,
	}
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
