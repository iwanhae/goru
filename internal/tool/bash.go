package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"goru/internal/llm"
)

const (
	bashKillGrace          = 2 * time.Second
	bashTailCapBytes       = defaultMaxBytes * 2
	bashFlushInterval      = 100 * time.Millisecond
	bashFlushThresholdByte = 4096
	spillFilePrefix        = "goru-bash-"
	spillFileSuffix        = ".log"
	spillFilePattern       = spillFilePrefix + "*" + spillFileSuffix
)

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
	newSpillFile      func(dir string) (spillWriter, error)
}

type spillWriter interface {
	io.WriteCloser
	Name() string
}

func createSpillFile(dir string) (spillWriter, error) {
	return os.CreateTemp(dir, spillFilePattern)
}

func PruneBashSpills(dir string, maxAge time.Duration) error {
	if maxAge <= 0 {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read bash spill dir: %w", err)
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

func NewBashToolWithOptions(opts BashOptions) (Tool, error) {
	if opts.DefaultTimeoutSec == nil {
		return nil, fmt.Errorf("bash tool: default_timeout_sec getter is required")
	}
	if opts.MaxTimeoutSec == nil {
		return nil, fmt.Errorf("bash tool: max_timeout_sec getter is required")
	}
	return &bashTool{
		workdir:           opts.Workdir,
		spillDir:          opts.SpillDir,
		defaultTimeoutSec: opts.DefaultTimeoutSec,
		maxTimeoutSec:     opts.MaxTimeoutSec,
		newSpillFile:      createSpillFile,
	}, nil
}

func (t *bashTool) timeouts() (defaultTimeoutSec, maxTimeoutSec int) {
	return t.defaultTimeoutSec(), t.maxTimeoutSec()
}

func (t *bashTool) Spec() llm.ToolSpec {
	defaultTimeout, maxTimeout := t.timeouts()
	return llm.ToolSpec{
		Name:        "bash",
		Description: fmt.Sprintf("Execute a shell command in the working directory via 'sh -c'. Returns combined stdout and stderr (tail-truncated to %d lines / %dKB; full output is saved to a temp file when truncated).", defaultMaxLines, defaultMaxBytes/1024),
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

type bashArgs struct {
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

	if len(p) >= bashTailCapBytes {
		b.tail = append(b.tail[:0], p[len(p)-bashTailCapBytes:]...)
	} else {
		b.tail = append(b.tail, p...)
		if len(b.tail) > bashTailCapBytes {
			trimmed := make([]byte, bashTailCapBytes)
			copy(trimmed, b.tail[len(b.tail)-bashTailCapBytes:])
			b.tail = trimmed
		}
	}

	b.totalBytes += len(p)
	b.newlineCount += bytes.Count(p, []byte{'\n'})
	b.lastByte = p[len(p)-1]

	b.pending = append(b.pending, p...)
	shouldFlush := len(b.pending) >= bashFlushThresholdByte || time.Since(b.lastFlush) >= bashFlushInterval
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
		emitOutput(b.ctx, chunk)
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

func (t *bashTool) Execute(ctx context.Context, raw json.RawMessage) Result {
	var args bashArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return Result{Output: fmt.Sprintf("invalid arguments: %v", err), IsError: true}
	}
	if strings.TrimSpace(args.Command) == "" {
		return Result{Output: "command is required", IsError: true}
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

	cmd := exec.CommandContext(cmdCtx, "sh", "-c", args.Command)
	cmd.Cancel = func() error { return os.ErrProcessDone }
	cmd.WaitDelay = bashKillGrace
	if t.workdir != "" {
		cmd.Dir = t.workdir
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	buf := newSyncBuffer(ctx, t.spillDir, t.newSpillFile)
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
			buf.flush(false)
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

	if killed {
		if errors.Is(cmdCtx.Err(), context.DeadlineExceeded) {
			out += fmt.Sprintf("\n[Command timed out after %ds]", timeoutSec)
		} else {
			out += "\n[Command cancelled]"
		}
		return Result{Output: out, IsError: true}
	}

	if errors.Is(waitErr, exec.ErrWaitDelay) {
		out += "\n[Background processes still hold the output pipe; output capture stopped]"
		return Result{Output: out}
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

func (t *bashTool) saveTail(tail string) (string, error) {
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
