package llm

import "strings"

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
