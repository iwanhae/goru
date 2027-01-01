package store

import (
	"fmt"
	"strings"

	"goru/internal/runner"
)

func normalizeSessionShell(shell string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(shell))
	if normalized == "" || normalized == runner.AutoChoice {
		return runner.AutoChoice, nil
	}
	if runner.IsKnownShellID(normalized) {
		return normalized, nil
	}
	return "", &FieldError{Field: "shell", Message: fmt.Sprintf("unknown shell %q", normalized)}
}
