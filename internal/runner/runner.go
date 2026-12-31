package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

const AutoChoice = "auto"

const (
	killGrace    = 2 * time.Second
	probeTimeout = 5 * time.Second
)

type Info struct {
	ID          string
	CommandHint string
}

type Request struct {
	Command string
	Dir     string
	Stdout  io.Writer
	Stderr  io.Writer
}

type Outcome struct {
	ExitCode int
	Killed   bool
	PipeHeld bool
	StartErr error
	WaitErr  error
}

type Runner interface {
	Info() Info
	Run(ctx context.Context, req Request) Outcome
}

type Catalog struct {
	runners []Runner
}

func NewCatalog(runners ...Runner) *Catalog {
	kept := make([]Runner, 0, len(runners))
	for _, r := range runners {
		if r != nil {
			kept = append(kept, r)
		}
	}
	return &Catalog{runners: kept}
}

func (c *Catalog) Names() []string {
	names := make([]string, len(c.runners))
	for i, r := range c.runners {
		names[i] = r.Info().ID
	}
	return names
}

func (c *Catalog) Default() (Runner, bool) {
	if len(c.runners) == 0 {
		return nil, false
	}
	return c.runners[0], true
}

func (c *Catalog) find(id string) (Runner, bool) {
	for _, r := range c.runners {
		if strings.EqualFold(r.Info().ID, id) {
			return r, true
		}
	}
	return nil, false
}

func (c *Catalog) availableText() string {
	names := c.Names()
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

func (c *Catalog) ValidateChoice(choice string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(choice))
	if normalized == "" || normalized == AutoChoice {
		return AutoChoice, nil
	}
	if _, ok := c.find(normalized); ok {
		return normalized, nil
	}
	available := c.availableText()
	if isKnownShellID(normalized) {
		return "", fmt.Errorf("shell %q is not available; available shells: %s", normalized, available)
	}
	return "", fmt.Errorf("unknown shell %q; available shells: %s", normalized, available)
}

func (c *Catalog) Resolve(choice string) (Runner, error) {
	normalized, err := c.ValidateChoice(choice)
	if err != nil {
		return nil, err
	}
	if normalized == AutoChoice {
		r, ok := c.Default()
		if !ok {
			return nil, errors.New("no shell available")
		}
		return r, nil
	}
	r, ok := c.find(normalized)
	if !ok {
		return nil, fmt.Errorf("shell %q is not available; available shells: %s", normalized, c.availableText())
	}
	return r, nil
}

func runCommand(ctx context.Context, cmd *exec.Cmd, req Request) Outcome {
	cmd.Cancel = func() error { return os.ErrProcessDone }
	cmd.WaitDelay = killGrace
	cmd.Dir = req.Dir
	cmd.Stdout = req.Stdout
	cmd.Stderr = req.Stderr
	configureProcess(cmd)
	if err := cmd.Start(); err != nil {
		return Outcome{StartErr: err}
	}
	tree, err := attachProcessTree(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return Outcome{StartErr: err}
	}
	defer tree.close()

	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()

	var waitErr error
	killed := false
	select {
	case waitErr = <-done:
	case <-ctx.Done():
		killed = true
		waitErr = tree.terminate(done)
	}
	if killed {
		return Outcome{Killed: true, PipeHeld: errors.Is(waitErr, exec.ErrWaitDelay)}
	}
	if waitErr == nil {
		return Outcome{}
	}
	if errors.Is(waitErr, exec.ErrWaitDelay) {
		return Outcome{PipeHeld: true}
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		return Outcome{ExitCode: exitErr.ExitCode()}
	}
	return Outcome{WaitErr: waitErr}
}
