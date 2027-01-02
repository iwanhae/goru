package opencode

import (
	"context"
	"time"
)

type QuotaWindow struct {
	Key      string     `json:"key"`
	Label    string     `json:"label"`
	UsedPct  int        `json:"used_pct"`
	Limited  bool       `json:"limited,omitempty"`
	ResetsAt *time.Time `json:"resets_at,omitempty"`
}

type Quota struct {
	Windows []QuotaWindow
}

const (
	QuotaErrorUnauthorized    = "unauthorized"
	QuotaErrorUnavailable     = "unavailable"
	QuotaErrorInvalidResponse = "invalid_response"
)

type QuotaError struct {
	Code    string
	Message string
}

func (e *QuotaError) Error() string {
	return e.Message
}

type QuotaReporter interface {
	Quota(ctx context.Context) (Quota, error)
}
