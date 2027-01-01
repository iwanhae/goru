package textutil

import (
	"testing"
	"unicode/utf8"
)

func TestTrimHeadTailUTF8Budgets(t *testing.T) {
	const mixed = "aé漢"
	for _, budget := range []int{0, -1} {
		if got := TrimHeadUTF8(mixed, budget); got != "" {
			t.Errorf("TrimHeadUTF8(%q, %d) = %q, want empty", mixed, budget, got)
		}
		if got := TrimTailUTF8(mixed, budget); got != "" {
			t.Errorf("TrimTailUTF8(%q, %d) = %q, want empty", mixed, budget, got)
		}
	}
	for _, tc := range []struct {
		budget int
		head   string
		tail   string
	}{
		{budget: 1, head: "a", tail: ""},
		{budget: 2, head: "a", tail: ""},
		{budget: 3, head: "aé", tail: "漢"},
		{budget: 4, head: "aé", tail: "漢"},
		{budget: 5, head: "aé", tail: "é漢"},
		{budget: 6, head: mixed, tail: mixed},
		{budget: 10, head: mixed, tail: mixed},
	} {
		if got := TrimHeadUTF8(mixed, tc.budget); got != tc.head {
			t.Errorf("TrimHeadUTF8(%q, %d) = %q, want %q", mixed, tc.budget, got, tc.head)
		}
		if got := TrimTailUTF8(mixed, tc.budget); got != tc.tail {
			t.Errorf("TrimTailUTF8(%q, %d) = %q, want %q", mixed, tc.budget, got, tc.tail)
		}
		if !utf8.ValidString(tc.head) || !utf8.ValidString(tc.tail) {
			t.Fatalf("expected valid UTF-8, got head=%q tail=%q", tc.head, tc.tail)
		}
	}
}

func TestSliceUTF8ContinuationOffsetsAndSmallLimit(t *testing.T) {
	const mixed = "aé漢"
	cases := []struct {
		name               string
		offset, limit      int
		want               string
		wantStart, wantEnd int
	}{
		{name: "normal slice", offset: 0, limit: 3, want: "aé", wantStart: 0, wantEnd: 3},
		{name: "cut before rune boundary", offset: 0, limit: 2, want: "a", wantStart: 0, wantEnd: 1},
		{name: "continuation offset advances to next rune", offset: 2, limit: 10, want: "漢", wantStart: 3, wantEnd: 6},
		{name: "continuation offset at end becomes empty", offset: 4, limit: 10, want: "", wantStart: 6, wantEnd: 6},
		{name: "offset equal total becomes empty", offset: 6, limit: 10, want: "", wantStart: 6, wantEnd: 6},
		{name: "offset past total stays at offset", offset: 9, limit: 10, want: "", wantStart: 9, wantEnd: 9},
		{name: "limit smaller than rune includes whole rune", offset: 1, limit: 1, want: "é", wantStart: 1, wantEnd: 3},
		{name: "limit smaller than last rune includes whole rune", offset: 3, limit: 1, want: "漢", wantStart: 3, wantEnd: 6},
		{name: "offset in rune and small limit includes next rune", offset: 2, limit: 1, want: "漢", wantStart: 3, wantEnd: 6},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, start, end := SliceUTF8(mixed, tc.offset, tc.limit)
			if got != tc.want || start != tc.wantStart || end != tc.wantEnd {
				t.Fatalf("SliceUTF8(%q, %d, %d) = %q, %d, %d; want %q, %d, %d",
					mixed, tc.offset, tc.limit, got, start, end, tc.want, tc.wantStart, tc.wantEnd)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("SliceUTF8 returned invalid UTF-8 %q", got)
			}
		})
	}
}

func TestUTF8PrefixLenPartialAndInvalidSequences(t *testing.T) {
	cases := []struct {
		name  string
		input []byte
		force bool
		want  int
	}{
		{name: "empty", input: nil, want: 0},
		{name: "valid ASCII", input: []byte("abc"), want: 3},
		{name: "valid multi-byte", input: []byte("aé漢"), want: 6},
		{name: "partial two-byte rune", input: []byte{'a', 0xc3}, want: 1},
		{name: "partial three-byte rune", input: []byte{'a', 0xe6, 0xbc}, want: 1},
		{name: "partial four-byte rune", input: []byte{'a', 0xf0, 0x9f, 0x98}, want: 1},
		{name: "lone continuation byte", input: []byte{'a', 0x80}, want: 1},
		{name: "invalid byte earlier flushes whole buffer", input: []byte{0xff, 'a', 'b', 'c'}, want: 4},
		{name: "force returns full partial buffer", input: []byte{'a', 0xc3}, force: true, want: 2},
		{name: "force returns invalid buffer", input: []byte{0xff, 'a'}, force: true, want: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := UTF8PrefixLen(tc.input, tc.force); got != tc.want {
				t.Fatalf("UTF8PrefixLen(%v, %v) = %d, want %d", tc.input, tc.force, got, tc.want)
			}
		})
	}
}
