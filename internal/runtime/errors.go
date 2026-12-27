package runtime

import (
	"errors"

	"goru/internal/agent"
)

var (
	ErrSessionNotFound  = errors.New("session not found")
	ErrSessionRunning   = errors.New("session is already running")
	ErrInvalidModel     = errors.New("invalid model")
	ErrInvalidInput     = errors.New("invalid input")
	ErrNothingToCompact = agent.ErrNothingToCompact
)
