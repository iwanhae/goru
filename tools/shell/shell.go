package shell

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"goru/core/llm"
	"goru/core/tool"
)

const (
	shellTailCapBytes       = defaultMaxBytes * 2
	shellFlushInterval      = 100 * time.Millisecond
	shellFlushThresholdByte = 4096
	spillFilePrefix         = "goru-shell-"
	spillFileSuffix         = ".log"
	spillFilePattern        = spillFilePrefix + "*" + spillFileSuffix
)

type ShellOptions struct {
	Workdir            string
	WorkdirFromContext func(ctx context.Context, fallback string) string
	SpillDir           string
	DefaultTimeoutSec  func() int
	MaxTimeoutSec      func() int
}

type shellTool struct {
	workdir            string
	workdirFromContext func(ctx context.Context, fallback string) string
	spillDir           string
	defaultTimeoutSec  func() int
	maxTimeoutSec      func() int
	newSpillFile       func(dir string) (spillWriter, error)
}

type spillWriter interface {
	io.WriteCloser
	Name() string
}

func createSpillFile(dir string) (spillWriter, error) {
	return os.CreateTemp(dir, spillFilePattern)
}

func PruneShellSpills(dir string, maxAge time.Duration) error {
	if maxAge <= 0 {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read shell spill dir: %w", err)
	}

	cutoff := time.Now().Add(-maxAge)
	var firstErr error
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, spillFilePrefix) || !strings.HasSuffix(name, spillFileSuffix) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if info.ModTime().Before(cutoff) {
			if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
				if firstErr == nil {
					firstErr = err
				}
			}
		}
	}
	return firstErr
}

func NewShellToolWithOptions(opts ShellOptions) (tool.Tool, error) {
	if opts.DefaultTimeoutSec == nil {
		return nil, fmt.Errorf("shell tool: default_timeout_sec getter is required")
	}
	if opts.MaxTimeoutSec == nil {
		return nil, fmt.Errorf("shell tool: max_timeout_sec getter is required")
	}
	return &shellTool{
		workdir:            opts.Workdir,
		workdirFromContext: opts.WorkdirFromContext,
		spillDir:           opts.SpillDir,
		defaultTimeoutSec:  opts.DefaultTimeoutSec,
		maxTimeoutSec:      opts.MaxTimeoutSec,
		newSpillFile:       createSpillFile,
	}, nil
}

func (t *shellTool) workdirFor(ctx context.Context) string {
	if t.workdirFromContext != nil {
		return t.workdirFromContext(ctx, t.workdir)
	}
	return t.workdir
}

func (t *shellTool) timeouts() (defaultTimeoutSec, maxTimeoutSec int) {
	return t.defaultTimeoutSec(), t.maxTimeoutSec()
}

func (t *shellTool) Spec() llm.ToolSpec {
	defaultTimeout, maxTimeout := t.timeouts()
	return llm.ToolSpec{
		Name:        "shell",
		Description: fmt.Sprintf("Execute a shell command in the working directory. Returns combined stdout and stderr (tail-truncated to %d lines / %dKB; full output is saved to a temp file when truncated).", defaultMaxLines, defaultMaxBytes/1024),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command": map[string]any{
					"type":        "string",
					"description": "Shell command to execute.",
				},
				"timeout": map[string]any{
					"type":        "integer",
					"description": fmt.Sprintf("Timeout in seconds (default: %d, max: %d, 0 for no timeout).", defaultTimeout, maxTimeout),
				},
			},
			"required": []string{"command"},
		},
	}
}

type shellArgs struct {
	Command string `json:"command"`
	Timeout *int   `json:"timeout"`
}

type syncBuffer struct {
	ctx          context.Context
	spillDir     string
	newSpillFile func(dir string) (spillWriter, error)
	mu           sync.Mutex
	emitMu       sync.Mutex
	tail         []byte
	totalBytes   int
	newlineCount int
	lastByte     byte
	spillFile    spillWriter
	spillPath    string
	spillErr     error
	pending      []byte
	lastFlush    time.Time
}

func newSyncBuffer(ctx context.Context, spillDir string, newSpillFile func(dir string) (spillWriter, error)) *syncBuffer {
	return &syncBuffer{
		ctx:          ctx,
		spillDir:     spillDir,
		newSpillFile: newSpillFile,
		lastFlush:    time.Now(),
	}
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}

	b.mu.Lock()
	if b.spillFile == nil && b.spillErr == nil && b.totalBytes+len(p) > defaultMaxBytes {
		b.openSpillLocked()
	}
	if b.spillFile != nil {
		if _, err := b.spillFile.Write(p); err != nil {
			b.discardSpillLocked(err)
		}
	}

	if len(p) >= shellTailCapBytes {
		b.tail = append(b.tail[:0], p[len(p)-shellTailCapBytes:]...)
	} else {
		b.tail = append(b.tail, p...)
		if len(b.tail) > shellTailCapBytes {
			trimmed := make([]byte, shellTailCapBytes)
			copy(trimmed, b.tail[len(b.tail)-shellTailCapBytes:])
			b.tail = trimmed
		}
	}

	b.totalBytes += len(p)
	b.newlineCount += bytes.Count(p, []byte{'\n'})
	b.lastByte = p[len(p)-1]

	b.pending = append(b.pending, p...)
	shouldFlush := len(b.pending) >= shellFlushThresholdByte || time.Since(b.lastFlush) >= shellFlushInterval
	b.mu.Unlock()

	if shouldFlush {
		b.emitPending(false)
	}
	return len(p), nil
}

func (b *syncBuffer) openSpillLocked() {
	f, err := b.newSpillFile(b.spillDir)
	if err != nil {
		b.spillErr = err
		return
	}
	b.spillFile, b.spillPath = f, f.Name()
	if len(b.tail) > 0 {
		if _, err := f.Write(b.tail); err != nil {
			b.discardSpillLocked(err)
		}
	}
}

func (b *syncBuffer) discardSpillLocked(err error) {
	b.spillErr = err
	if b.spillFile != nil {
		_ = b.spillFile.Close()
		b.spillFile = nil
	}
	if b.spillPath != "" {
		_ = os.Remove(b.spillPath)
		b.spillPath = ""
	}
}

func (b *syncBuffer) drainPendingLocked(force bool) string {
	if len(b.pending) == 0 {
		return ""
	}
	cut := utf8PrefixLen(b.pending, force)
	if cut == 0 {
		return ""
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

func (b *syncBuffer) flush(force bool) {
	b.emitPending(force)
}

func (b *syncBuffer) emitPending(force bool) {
	b.emitMu.Lock()
	defer b.emitMu.Unlock()
	b.mu.Lock()
	chunk := b.drainPendingLocked(force)
	b.mu.Unlock()
	if chunk != "" {
		tool.EmitOutput(b.ctx, chunk)
	}
}

func (b *syncBuffer) close() (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.spillFile != nil {
		err := b.spillFile.Close()
		b.spillFile = nil
		if err != nil {
			b.discardSpillLocked(err)
		}
	}
	return b.spillPath, b.spillErr
}

func (b *syncBuffer) tailString() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.tail)
}

func (b *syncBuffer) totalLines() int {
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

func (t *shellTool) Execute(ctx context.Context, raw json.RawMessage) tool.Result {
	var args shellArgs
	if res := tool.DecodeArgs(raw, &args); res != nil {
		return *res
	}
	if strings.TrimSpace(args.Command) == "" {
		return tool.Result{Output: "command is required", IsError: true}
	}
	r := RunnerFromContext(ctx)
	if r == nil {
		return tool.Result{Output: "shell runner is not configured", IsError: true}
	}

	timeoutSec, maxTimeoutSec := t.timeouts()
	hasTimeout := true
	if args.Timeout != nil {
		switch {
		case *args.Timeout <= 0:
			hasTimeout = false
		case *args.Timeout > maxTimeoutSec:
			timeoutSec = maxTimeoutSec
		default:
			timeoutSec = *args.Timeout
		}
	}

	cmdCtx := ctx
	var cancel context.CancelFunc
	if hasTimeout {
		cmdCtx, cancel = context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
		defer cancel()
	}

	buf := newSyncBuffer(ctx, t.spillDir, t.newSpillFile)
	req := Request{Command: args.Command, Dir: t.workdirFor(ctx), Stdout: buf, Stderr: buf}

	done := make(chan Outcome, 1)
	go func() {
		done <- r.Run(cmdCtx, req)
	}()

	ticker := time.NewTicker(shellFlushInterval)
	defer ticker.Stop()

	var outcome Outcome
loop:
	for {
		select {
		case outcome = <-done:
			break loop
		case <-ticker.C:
			buf.flush(false)
		}
	}

	if outcome.StartErr != nil {
		return tool.Result{Output: fmt.Sprintf("failed to start command: %v", outcome.StartErr), IsError: true}
	}

	buf.flush(true)
	spillPath, spillErr := buf.close()

	tailOut := buf.tailString()
	out, truncated, kept, tailLines := truncateTail(tailOut, defaultMaxLines, defaultMaxBytes)
	total := max(buf.totalLines(), tailLines)
	if truncated || spillPath != "" {
		if spillPath == "" && spillErr == nil {
			spillPath, spillErr = t.saveTail(tailOut)
		}
		detail := ".]"
		switch {
		case spillErr != nil:
			detail = fmt.Sprintf(".] (saving the full output failed: %v)", spillErr)
		case spillPath != "":
			detail = fmt.Sprintf(". Full output saved to %s]", spillPath)
		}
		out = fmt.Sprintf("[Output truncated; showing last %d lines of %d%s\n%s", kept, total, detail, out)
	}
	if out == "" {
		out = "(no output)"
	}

	if outcome.Killed {
		if errors.Is(cmdCtx.Err(), context.DeadlineExceeded) {
			out += fmt.Sprintf("\n[Command timed out after %ds]", timeoutSec)
		} else {
			out += "\n[Command cancelled]"
		}
		return tool.Result{Output: out, IsError: true}
	}

	if outcome.PipeHeld {
		out += "\n[Background processes still hold the output pipe; output capture stopped]"
		return tool.Result{Output: out}
	}

	if outcome.WaitErr != nil {
		out += fmt.Sprintf("\n[Error: %v]", outcome.WaitErr)
		return tool.Result{Output: out, IsError: true}
	}

	if outcome.ExitCode != 0 {
		out += fmt.Sprintf("\n[Exit code: %d]", outcome.ExitCode)
		return tool.Result{Output: out, IsError: true}
	}

	return tool.Result{Output: out}
}

func (t *shellTool) saveTail(tail string) (string, error) {
	f, err := t.newSpillFile(t.spillDir)
	if err != nil {
		return "", err
	}
	_, werr := io.WriteString(f, tail)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		_ = os.Remove(f.Name())
		return "", errors.Join(werr, cerr)
	}
	return f.Name(), nil
}
