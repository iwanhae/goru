//go:build windows

package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsBashDiscoveryExcludesWSL(t *testing.T) {
	if sysRoot := os.Getenv("SystemRoot"); sysRoot != "" {
		if !isWSLBashPath(filepath.Join(sysRoot, "System32", "bash.exe")) {
			t.Error("System32 bash.exe must be excluded")
		}
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		if !isWSLBashPath(filepath.Join(local, "Microsoft", "WindowsApps", "bash.exe")) {
			t.Error("WindowsApps bash.exe alias must be excluded")
		}
	}
	if isWSLBashPath(`C:\Program Files\Git\usr\bin\bash.exe`) {
		t.Error("Git Bash must not be treated as the WSL launcher")
	}
}

func TestWindowsCmdQuoting(t *testing.T) {
	r := detectedRunner(t, "cmd")
	var stdout, stderr strings.Builder
	out := r.Run(context.Background(), Request{
		Command: `powershell -NoProfile -NonInteractive -Command "Write-Output 'quoted value'"`,
		Stdout:  &stdout,
		Stderr:  &stderr,
	})
	if out.StartErr != nil || out.WaitErr != nil || out.Killed || out.PipeHeld || out.ExitCode != 0 {
		t.Fatalf("unexpected outcome: %+v stderr=%q", out, stderr.String())
	}
	if !strings.Contains(stdout.String(), "quoted value") {
		t.Fatalf("stdout = %q, want quoted value", stdout.String())
	}
}
