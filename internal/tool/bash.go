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
	"unicode/utf8"

	"goru/internal/llm"
)

const (
	defaultBashTimeoutSec  = 30
	maxBashTimeoutSec      = 300
	bashFlushInterval      = 100 * time.Millisecond
	bashFlushThresholdByte = 4096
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

// syncBuffer is a goroutine-safe bytes.Buffer for combined stdout/stderr capture
// with throttled live output streaming.
type syncBuffer struct {
	ctx       context.Context
	mu        sync.Mutex
	buf       bytes.Buffer
	pending   []byte
	lastFlush time.Time
}

func newSyncBuffer(ctx context.Context) *syncBuffer {
	return &syncBuffer{
		ctx:       ctx,
		lastFlush: time.Now(),
	}
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	var chunk string
	b.mu.Lock()
	n, err := b.buf.Write(p)
	b.pending = append(b.pending, p...)
	if len(b.pending) >= bashFlushThresholdByte || time.Since(b.lastFlush) >= bashFlushInterval {
		chunk = b.drainPendingLocked(false)
	}
	b.mu.Unlock()

	if chunk != "" {
		EmitOutput(b.ctx, chunk)
	}
	return n, err
}

// drainPendingLocked returns complete UTF-8 bytes from pending (or all bytes if force is true).
// Must be called with b.mu held.
func (b *syncBuffer) drainPendingLocked(force bool) string {
	if len(b.pending) == 0 {
		return ""
	}
	cut := len(b.pending)
	if !force {
		for cut > 0 && !utf8.Valid(b.pending[:cut]) {
			if len(b.pending)-cut >= 3 {
				cut = len(b.pending)
				break
			}
			cut--
		}
		if cut == 0 {
			return ""
		}
	}
	chunk := string(b.pending[:cut])
	if cut == len(b.pending) {
		b.pending = b.pending[:0]
	} else {
		remaining := append([]byte(nil), b.pending[cut:]...)
		b.pending = remaining
	}
	b.lastFlush = time.Now()
	return chunk
}

// Flush emits any complete buffered output immediately.
func (b *syncBuffer) Flush(force bool) {
	b.mu.Lock()
	chunk := b.drainPendingLocked(force)
	b.mu.Unlock()
	if chunk != "" {
		EmitOutput(b.ctx, chunk)
	}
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

	buf := newSyncBuffer(ctx)
	cmd.Stdout = buf
	cmd.Stderr = buf

	if err := cmd.Start(); err != nil {
		return Result{Output: fmt.Sprintf("failed to start command: %v", err), IsError: true}
	}

	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()

	ticker := time.NewTicker(bashFlushInterval)
	defer ticker.Stop()

	var waitErr error
	killed := false
loop:
	for {
		select {
		case waitErr = <-done:
			break loop
		case <-ticker.C:
			buf.Flush(false)
		case <-cmdCtx.Done():
			killed = true
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			waitErr = <-done
			break loop
		}
	}
	buf.Flush(true)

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
