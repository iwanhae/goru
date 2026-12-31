package store

import (
	"os"
	"strings"
)

func APIKeyEnvVar(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "${") && strings.HasSuffix(trimmed, "}") && len(trimmed) > 3 {
		name := trimmed[2 : len(trimmed)-1]
		if isEnvVarName(name) {
			return name, true
		}
	}
	if strings.HasPrefix(trimmed, "$") && len(trimmed) > 1 {
		name := trimmed[1:]
		if isEnvVarName(name) {
			return name, true
		}
	}
	return "", false
}

func ResolveAPIKey(raw string) string {
	if name, ok := APIKeyEnvVar(raw); ok {
		return os.Getenv(name)
	}
	return raw
}

func isEnvVarName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isLetter := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLetter {
			return false
		}
		if !isLetter && !isDigit {
			return false
		}
	}
	return true
}

func NormalizeAPIKeyValue(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", &FieldError{Field: "api_key", Message: "api_key value must not be empty"}
	}
	if strings.HasPrefix(trimmed, "$") {
		name, ok := APIKeyEnvVar(trimmed)
		if !ok {
			return "", &FieldError{Field: "api_key", Message: "api_key environment reference must be $NAME or ${NAME}"}
		}
		return "${" + name + "}", nil
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < 0x20 || trimmed[i] == 0x7f {
			return "", &FieldError{Field: "api_key", Message: "api_key must not contain control characters"}
		}
	}
	return trimmed, nil
}
