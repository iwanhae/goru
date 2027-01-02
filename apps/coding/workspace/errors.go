package workspace

import (
	"errors"

	"goru/core/session"
)

var (
	ErrSessionNotFound  = errors.New("session not found")
	ErrInvalidModel     = errors.New("invalid model")
	ErrInvalidInput     = errors.New("invalid input")
	ErrNothingToCompact = session.ErrNothingCompact
)
