package llm

import (
	"errors"
	"fmt"
	"testing"
)

func TestRedactSecretsAndError(t *testing.T) {
	if got := RedactSecrets("abcdef", "abc", "abcdef"); got != "***" {
		t.Fatalf("overlapping secrets must be replaced longest-first, got %q", got)
	}
	if got := RedactSecrets("visible", "", ""); got != "visible" {
		t.Fatalf("empty secrets must be ignored, got %q", got)
	}
	if got := RedactSecrets("", "abc"); got != "" {
		t.Fatalf("empty text must stay empty, got %q", got)
	}

	sentinel := errors.New("plain failure")
	if got := RedactError(sentinel, "abc"); got == nil || got.Error() != sentinel.Error() || errors.Unwrap(got) != nil || !errors.Is(got, sentinel) {
		t.Fatalf("unchanged error must be returned as-is, got %v", got)
	}
	if got := RedactError(nil, "abc"); got != nil {
		t.Fatalf("nil error must stay nil, got %v", got)
	}

	base := errors.New("secret abc token")
	wrapped := fmt.Errorf("outer: %w", base)
	redacted := RedactError(wrapped, "", "abc")
	if redacted.Error() != "outer: secret *** token" {
		t.Fatalf("unexpected redacted error text: %q", redacted.Error())
	}
	if !errors.Is(redacted, wrapped) || !errors.Is(redacted, base) {
		t.Fatalf("redaction must preserve unwrapping: %v", redacted)
	}
}
