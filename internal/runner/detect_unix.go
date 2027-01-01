//go:build unix

package runner

import "os/exec"

func bashExecutables() []string {
	return lookPathExecutables("bash")
}

func shExecutables() []string {
	return lookPathExecutables("sh")
}

func powerShellExecutables() []string {
	return lookPathExecutables("pwsh", "powershell")
}

func cmdExecutables() []string {
	return nil
}

var cmdConfigure func(*exec.Cmd, string, string)
