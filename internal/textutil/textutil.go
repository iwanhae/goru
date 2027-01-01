package textutil

import "unicode/utf8"

func TrimHeadUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func TrimTailUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

func SliceUTF8(s string, offset, limit int) (string, int, int) {
	total := len(s)
	if offset >= total {
		return "", offset, offset
	}
	for offset < total && !utf8.RuneStart(s[offset]) {
		offset++
	}
	if offset >= total {
		return "", offset, offset
	}
	end := min(offset+limit, total)
	if end < total {
		for end > offset && !utf8.RuneStart(s[end]) {
			end--
		}
		if end == offset {
			_, size := utf8.DecodeRuneInString(s[offset:])
			end = min(offset+size, total)
		}
	}
	return s[offset:end], offset, end
}

func UTF8PrefixLen(p []byte, force bool) int {
	cut := len(p)
	if force {
		return cut
	}
	for cut > 0 && !utf8.Valid(p[:cut]) {
		if len(p)-cut >= 3 {
			return len(p)
		}
		cut--
	}
	return cut
}
