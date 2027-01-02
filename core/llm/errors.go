package llm

import (
	"cmp"
	"slices"
	"strings"
)

type redactedError struct {
	err error
	msg string
}

func (e *redactedError) Error() string {
	return e.msg
}

func (e *redactedError) Unwrap() error {
	return e.err
}

var nonOverflowPatterns = []string{
	"rate limit",
	"rate_limit",
	"too many requests",
	"http 429",
	"quota exceeded",
}

var overflowPatterns = []string{
	"context length",
	"maximum context",
	"context_length_exceeded",
	"too many tokens",
	"prompt is too long",
	"exceeds the context",
	"input is too long",
	"max_tokens_exceeded",
	"http 413",
	"request too large",
	"context window",
	"token limit",
}

func RedactSecrets(text string, secrets ...string) string {
	if text == "" {
		return text
	}
	ordered := make([]string, 0, len(secrets))
	for _, secret := range secrets {
		if secret != "" {
			ordered = append(ordered, secret)
		}
	}
	slices.SortFunc(ordered, func(a, b string) int {
		if len(a) != len(b) {
			return cmp.Compare(len(b), len(a))
		}
		return cmp.Compare(a, b)
	})
	for _, secret := range ordered {
		text = strings.ReplaceAll(text, secret, "***")
	}
	return text
}

func RedactError(err error, secrets ...string) error {
	return RedactErrorWith(err, func(text string) string {
		return RedactSecrets(text, secrets...)
	})
}

func RedactErrorWith(err error, redact func(string) string) error {
	if err == nil || redact == nil {
		return err
	}
	sanitized := redact(err.Error())
	if sanitized == err.Error() {
		return err
	}
	return &redactedError{err: err, msg: sanitized}
}

func IsContextOverflowError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, pat := range nonOverflowPatterns {
		if strings.Contains(msg, pat) {
			return false
		}
	}
	for _, pat := range overflowPatterns {
		if strings.Contains(msg, pat) {
			return true
		}
	}
	return false
}
