package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"goru/internal/llm"
)

const (
	defaultBashTimeoutSec  = 120
	maxBashTimeoutSec      = 600
	bashKillGrace          = 2 * time.Second
	bashRollingCapBytes    = DefaultMaxBytes * 2
	bashFlushInterval      = 100 * time.Millisecond
	bashFlushThresholdByte = 4096
)

// BashOptions configures bash execution behavior.
type BashOptions struct {
	Workdir           string
	SpillDir          string
	DefaultTimeoutSec func() int
	MaxTimeoutSec     func() int
}

type bashTool struct {
	workdir           string
	spillDir          string
	defaultTimeoutSec func() int
	maxTimeoutSec     func() int
}

// NewBashTool creates a tool that executes shell commands via sh -c with process-group cleanup.
func NewBashTool(workdir string) Tool {
	return NewBashToolWithOptions(BashOptions{Workdir: workdir})
}

// NewBashToolWithOptions creates a bash tool with customizable spill dir and timeout providers.
func NewBashToolWithOptions(opts BashOptions) Tool {
	return &bashTool{
		workdir:           opts.Workdir,
		spillDir:          opts.SpillDir,
		defaultTimeoutSec: opts.DefaultTimeoutSec,
		maxTimeoutSec:     opts.MaxTimeoutSec,
	}
}

func (t *bashTool) Spec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        "bash",
		Description: "Execute a shell command in the working directory via 'sh -c'. Returns combined stdout and stderr (tail-truncated to 2000 lines / 50KB; full output is saved to a temp file when truncated).",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command": map[string]any{
					"type":        "string",
					"description": "Shell command to execute.",
				},
				"timeout": map[string]any{
					"type":        "integer",
					"description": "Timeout in seconds (default: 120, max: 600, 0 for no timeout).",
				},
			},
			"required": []string{"command"},
		},
	}
}

type bashArgs struct {
	Command string `json:"command"`
	Timeout *int   `json:"timeout"`
}

// syncBuffer is a goroutine-safe rolling tail buffer for combined stdout/stderr capture
// with throttled live output streaming and temp file spill when exceeding DefaultMaxBytes.
type syncBuffer struct {
	ctx          context.Context
	spillDir     string
	mu           sync.Mutex
	tail         []byte
	totalBytes   int
	newlineCount int
	lastByte     byte
	spillFile    *os.File
	spillPath    string
	spillErr     error
	pending      []byte
	lastFlush    time.Time
}

func newSyncBuffer(ctx context.Context, spillDir string) *syncBuffer {
	return &syncBuffer{
		ctx:       ctx,
		spillDir:  spillDir,
		lastFlush: time.Now(),
	}
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}

	var chunk string
	b.mu.Lock()
	if b.spillFile == nil && b.spillErr == nil && b.totalBytes+len(p) > DefaultMaxBytes {
		f, err := os.CreateTemp(b.spillDir, "goru-bash-*.log")
		if err != nil {
			b.spillErr = err
		} else {
			if len(b.tail) > 0 {
				if _, werr := f.Write(b.tail); werr != nil {
					b.spillErr = werr
					_ = f.Close()
					_ = os.Remove(f.Name())
				}
			}
			if b.spillErr == nil {
				b.spillFile = f
				b.spillPath = f.Name()
			}
		}
	}
	if b.spillFile != nil {
		if _, werr := b.spillFile.Write(p); werr != nil {
			b.spillErr = werr
		}
	}

	if len(p) >= bashRollingCapBytes {
		b.tail = append(b.tail[:0], p[len(p)-bashRollingCapBytes:]...)
	} else {
		b.tail = append(b.tail, p...)
		if len(b.tail) > bashRollingCapBytes {
			trimmed := make([]byte, bashRollingCapBytes)
			copy(trimmed, b.tail[len(b.tail)-bashRollingCapBytes:])
			b.tail = trimmed
		}
	}

	b.totalBytes += len(p)
	b.newlineCount += bytes.Count(p, []byte{'\n'})
	b.lastByte = p[len(p)-1]

	b.pending = append(b.pending, p...)
	if len(b.pending) >= bashFlushThresholdByte || time.Since(b.lastFlush) >= bashFlushInterval {
		chunk = b.drainPendingLocked(false)
	}
	b.mu.Unlock()

	if chunk != "" {
		EmitOutput(b.ctx, chunk)
	}
	return len(p), nil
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

// Close closes the spill file (if any) and returns its path.
func (b *syncBuffer) Close() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.spillFile != nil {
		_ = b.spillFile.Close()
		b.spillFile = nil
	}
	return b.spillPath
}

// TailString returns the buffered tail bytes as a string.
func (b *syncBuffer) TailString() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.tail)
}

// TotalLines returns the total number of logical lines observed across all writes.
func (b *syncBuffer) TotalLines() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.totalBytes == 0 {
		return 0
	}
	if b.lastByte == '\n' {
		return b.newlineCount
	}
	return b.newlineCount + 1
}

func (t *bashTool) Execute(ctx context.Context, raw json.RawMessage) Result {
	var args bashArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return Result{Output: fmt.Sprintf("invalid arguments: %v", err), IsError: true}
	}
	if strings.TrimSpace(args.Command) == "" {
		return Result{Output: "command is required", IsError: true}
	}

	timeoutSec := defaultBashTimeoutSec
	if t.defaultTimeoutSec != nil {
		if v := t.defaultTimeoutSec(); v > 0 {
			timeoutSec = v
		}
	}
	maxTimeoutSec := maxBashTimeoutSec
	if t.maxTimeoutSec != nil {
		if v := t.maxTimeoutSec(); v > 0 {
			maxTimeoutSec = v
		}
	}
	hasTimeout := true
	if args.Timeout != nil {
		if *args.Timeout <= 0 {
			hasTimeout = false
		} else if *args.Timeout > maxTimeoutSec {
			timeoutSec = maxTimeoutSec
		} else {
			timeoutSec = *args.Timeout
		}
	}

	cmdCtx := ctx
	var cancel context.CancelFunc
	if hasTimeout {
		cmdCtx, cancel = context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
		defer cancel()
	}

	cmd := exec.Command("sh", "-c", args.Command)
	if t.workdir != "" {
		cmd.Dir = t.workdir
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	buf := newSyncBuffer(ctx, t.spillDir)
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
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
			select {
			case waitErr = <-done:
			case <-time.After(bashKillGrace):
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
				waitErr = <-done
			}
			break loop
		}
	}
	buf.Flush(true)
	spillPath := buf.Close()

	tailOut := buf.TailString()
	out, truncated, kept, tailLines := TruncateTail(tailOut, DefaultMaxLines, DefaultMaxBytes)
	totalLines := buf.TotalLines()
	if totalLines < tailLines {
		totalLines = tailLines
	}
	if truncated || spillPath != "" {
		if spillPath == "" {
			if f, err := os.CreateTemp(t.spillDir, "goru-bash-*.log"); err == nil {
				_, werr := f.WriteString(tailOut)
				cerr := f.Close()
				if werr == nil && cerr == nil {
					spillPath = f.Name()
				} else {
					_ = os.Remove(f.Name())
				}
			}
		}
		if spillPath != "" {
			out = fmt.Sprintf("[Output truncated; showing last %d lines of %d. Full output saved to %s]\n%s", kept, totalLines, spillPath, out)
		} else {
			out = fmt.Sprintf("[Output truncated; showing last %d lines of %d.]\n%s", kept, totalLines, out)
		}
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
