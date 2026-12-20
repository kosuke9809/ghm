package output

import "testing"

func TestOneLine(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"plain", "Fix the thing: 日本語 👩‍💻 (#12)", "Fix the thing: 日本語 👩‍💻 (#12)"},
		{"escape sequence", "a\x1b[2K\x1b[1Ab", "a [2K [1Ab"},
		{"line breaks and tab", "a\r\nb\tc", "a  b c"},
		{"backspace and delete", "a\bb\x7fc", "a b c"},
		{"one-rune CSI", "a\u009b2Kb", "a 2Kb"},
		{"right-to-left override", "a\u202eb\u2066c", "a b c"},
		{"line separator", "a\u2028b\u2029c", "a b c"},
		{"broken UTF-8", "a\x9bb", "a\ufffdb"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := OneLine(tt.in); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
