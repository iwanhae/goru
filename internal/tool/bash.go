package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"goru/internal/llm"
)

const (
	defaultBashTimeoutSec = 30
	maxBashTimeoutSec     = 300
)

type bashTool struct {
	workdir string
}

// NewBashTool creates a tool that executes shell commands via sh -c with process-group cleanup.
func NewBashTool(workdir string) Tool {
	return &bashTool{workdir: workdir}
}

func (t *bashTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        "bash",
		Description: "Execute a shell command in the working directory via 'sh -c'. Returns combined stdout and stderr (tail-truncated to 2000 lines / 50KB).",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command": map[string]any{
					"type":        "string",
					"description": "Shell command to execute.",
				},
				"timeout": map[string]any{
					"type":        "integer",
					"description": "Timeout in seconds (default: 30, max: 300).",
				},
			},
			"required": []string{"command"},
		},
	}
}

type bashArgs struct {
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

// syncBuffer is a goroutine-safe bytes.Buffer for combined stdout/stderr capture.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (t *bashTool) Execute(ctx context.Context, raw json.RawMessage) Result {
	var args bashArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return Result{Output: fmt.Sprintf("invalid arguments: %v", err), IsError: true}
	}
	if strings.TrimSpace(args.Command) == "" {
		return Result{Output: "command is required", IsError: true}
	}

	timeoutSec := args.Timeout
	if timeoutSec <= 0 {
		timeoutSec = defaultBashTimeoutSec
	}
	if timeoutSec > maxBashTimeoutSec {
		timeoutSec = maxBashTimeoutSec
	}

	cmdCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
	defer cancel()

	cmd := exec.Command("sh", "-c", args.Command)
	if t.workdir != "" {
		cmd.Dir = t.workdir
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	var buf syncBuffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf

	if err := cmd.Start(); err != nil {
		return Result{Output: fmt.Sprintf("failed to start command: %v", err), IsError: true}
	}

	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()

	var waitErr error
	killed := false
	select {
	case waitErr = <-done:
	case <-cmdCtx.Done():
		killed = true
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		waitErr = <-done
	}

	rawOut := buf.String()
	out, truncated, kept, total := TruncateTail(rawOut, DefaultMaxLines, DefaultMaxBytes)
	if truncated {
		out = fmt.Sprintf("[Output truncated; showing last %d lines of %d.]\n%s", kept, total, out)
	}
	if out == "" {
		out = "(no output)"
	}

	if killed {
		if errors.Is(cmdCtx.Err(), context.DeadlineExceeded) {
			out += fmt.Sprintf("\n[Command timed out after %ds]", timeoutSec)
		} else {
			out += "\n[Command cancelled]"
		}
		return Result{Output: out, IsError: true}
	}

	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			out += fmt.Sprintf("\n[Exit code: %d]", exitErr.ExitCode())
		} else {
			out += fmt.Sprintf("\n[Error: %v]", waitErr)
		}
		return Result{Output: out, IsError: true}
	}

	return Result{Output: out}
}
