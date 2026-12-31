package runner

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestShellRecipeArgsAndHints(t *testing.T) {
	recipes := make(map[string]shellRecipe)
	for _, recipe := range shellRecipes() {
		recipes[recipe.id] = recipe
	}

	wantArgs := map[string][]string{
		"bash":       {"-c", "echo hi"},
		"sh":         {"-c", "echo hi"},
		"powershell": {"-NoProfile", "-NonInteractive", "-Command", "echo hi"},
	}
	if runtime.GOOS == "windows" {
		wantArgs["cmd"] = []string{"/D", "/S", "/C", "echo hi"}
	}
	if len(recipes) != len(wantArgs) {
		t.Fatalf("shellRecipes() returned %d recipes, want %d", len(recipes), len(wantArgs))
	}
	for id, want := range wantArgs {
		recipe, ok := recipes[id]
		if !ok {
			t.Errorf("shellRecipes() is missing %q", id)
			continue
		}
		if got := recipe.args("echo hi"); !slices.Equal(got, want) {
			t.Errorf("%s args = %v, want %v", id, got, want)
		}
	}

	for _, tc := range []struct {
		name string
		got  string
		want string
	}{
		{name: "bash", got: posixHint(filepath.Join("usr", "bin", "bash.exe")), want: "bash -c"},
		{name: "sh", got: posixHint(filepath.Join("bin", "sh")), want: "sh -c"},
		{name: "powershell", got: powershellHint(filepath.Join("opt", "pwsh.exe")), want: "pwsh -NoProfile -NonInteractive -Command"},
		{name: "cmd", got: cmdHint(filepath.Join("Windows", "System32", "cmd.exe")), want: "cmd.exe /C"},
	} {
		if tc.got != tc.want {
			t.Errorf("%s hint = %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}

func TestDetectOrderAndInfo(t *testing.T) {
	cat := Detect()
	names := cat.Names()
	if len(names) == 0 {
		t.Skip("no supported shell found on PATH")
	}
	order := map[string]int{"bash": 0, "sh": 1, "powershell": 2, "cmd": 3}
	last := -1
	for _, id := range names {
		pos, ok := order[id]
		if !ok {
			t.Fatalf("Detect returned unknown shell ID %q", id)
		}
		if pos <= last {
			t.Errorf("Detect returned shells out of order: %v", names)
		}
		last = pos
		if id == "cmd" && runtime.GOOS != "windows" {
			t.Errorf("Detect returned cmd on %s", runtime.GOOS)
		}
		r, err := cat.Resolve(id)
		if err != nil {
			t.Fatalf("Resolve(%q) failed: %v", id, err)
		}
		info := r.Info()
		if info.ID != id {
			t.Errorf("Info().ID = %q, want %q", info.ID, id)
		}
		if info.CommandHint == "" {
			t.Errorf("Info().CommandHint for %q is empty", id)
		}
	}
}

func detectedRunner(t *testing.T, id string) Runner {
	t.Helper()
	r, err := Detect().Resolve(id)
	if err != nil {
		t.Skipf("shell %q is not available: %v", id, err)
	}
	return r
}

func exitCommand(id string) string {
	switch id {
	case "bash", "sh":
		return "printf 'out'; printf 'err' >&2; exit 7"
	case "powershell":
		return "[Console]::Out.Write('out'); [Console]::Error.Write('err'); exit 7"
	case "cmd":
		return "echo out & echo err 1>&2 & exit 7"
	}
	return ""
}

func readMarkerCommand(id string) string {
	switch id {
	case "bash", "sh":
		return "cat marker.txt"
	case "powershell":
		return "Get-Content -Raw marker.txt"
	case "cmd":
		return "type marker.txt"
	}
	return ""
}

func pipeHeldCommand(id string) (string, bool) {
	switch id {
	case "bash", "sh":
		return "sleep 5 &", true
	case "cmd":
		return `start /b "" ping -n 6 127.0.0.1 >nul`, true
	case "powershell":
		if runtime.GOOS == "windows" {
			return "Start-Process -FilePath ping.exe -ArgumentList '-n','6','127.0.0.1' -NoNewWindow", true
		}
		return "Start-Process -FilePath sleep -ArgumentList 5 -NoNewWindow", true
	}
	return "", false
}

func TestRunThroughDetectedShells(t *testing.T) {
	cat := Detect()
	names := cat.Names()
	if len(names) == 0 {
		t.Skip("no supported shell found on PATH")
	}
	for _, id := range names {
		t.Run(id, func(t *testing.T) {
			r, err := cat.Resolve(id)
			if err != nil {
				t.Fatalf("Resolve(%q) failed: %v", id, err)
			}
			t.Run("exit code stdout stderr", func(t *testing.T) {
				var stdout, stderr strings.Builder
				out := r.Run(context.Background(), Request{Command: exitCommand(id), Stdout: &stdout, Stderr: &stderr})
				if out.StartErr != nil {
					t.Fatalf("StartErr = %v", out.StartErr)
				}
				if out.WaitErr != nil || out.Killed || out.PipeHeld {
					t.Fatalf("unexpected outcome: %+v", out)
				}
				if out.ExitCode != 7 {
					t.Fatalf("ExitCode = %d, want 7", out.ExitCode)
				}
				if !strings.Contains(stdout.String(), "out") {
					t.Errorf("stdout = %q, want out", stdout.String())
				}
				if !strings.Contains(stderr.String(), "err") {
					t.Errorf("stderr = %q, want err", stderr.String())
				}
			})
			t.Run("success and dir", func(t *testing.T) {
				dir := t.TempDir()
				if err := os.WriteFile(filepath.Join(dir, "marker.txt"), []byte("marker-content"), 0o600); err != nil {
					t.Fatalf("write marker: %v", err)
				}
				var stdout, stderr strings.Builder
				out := r.Run(context.Background(), Request{Command: readMarkerCommand(id), Dir: dir, Stdout: &stdout, Stderr: &stderr})
				if out.StartErr != nil || out.WaitErr != nil || out.Killed || out.PipeHeld || out.ExitCode != 0 {
					t.Fatalf("unexpected outcome: %+v", out)
				}
				if !strings.Contains(stdout.String(), "marker-content") {
					t.Errorf("stdout = %q, want marker-content", stdout.String())
				}
				if stderr.Len() != 0 {
					t.Errorf("stderr = %q, want empty", stderr.String())
				}
			})
			t.Run("pipe held", func(t *testing.T) {
				command, ok := pipeHeldCommand(id)
				if !ok {
					t.Fatalf("no pipe-held command for %q", id)
				}
				var stdout, stderr strings.Builder
				out := r.Run(context.Background(), Request{Command: command, Stdout: &stdout, Stderr: &stderr})
				if out.StartErr != nil {
					t.Fatalf("StartErr = %v", out.StartErr)
				}
				if out.WaitErr != nil || out.Killed || !out.PipeHeld || out.ExitCode != 0 {
					t.Fatalf("unexpected outcome: %+v", out)
				}
			})
		})
	}
}

func TestShellRunnerStartFailure(t *testing.T) {
	r := &shellRunner{
		info: Info{ID: "missing", CommandHint: "missing"},
		exe:  filepath.Join(t.TempDir(), "does-not-exist"),
		args: posixArgs,
	}
	out := r.Run(context.Background(), Request{Command: "echo hi"})
	if out.StartErr == nil {
		t.Fatal("StartErr = nil, want start failure")
	}
	if out.Killed || out.PipeHeld || out.ExitCode != 0 || out.WaitErr != nil {
		t.Fatalf("start failure outcome = %+v, want only StartErr", out)
	}
}
