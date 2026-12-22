package output

import (
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Guard makes the streams of io that are terminals show, instead of obey, the
// control characters written to them. Titles, bodies, logs and error messages
// are other people's text, and an escape sequence in them could write over the
// screen or set the clipboard. A stream that is no terminal stays as it is.
func (io IO) Guard() IO {
	if io.Terminal {
		io.Out = &guard{w: io.Out}
	}
	if io.ErrTerminal {
		io.Err = &guard{w: io.Err}
	}
	return io
}

// Raw is w without its guard, for the escape sequences of ghm itself. What
// anyone else wrote has to go through Visible first.
func Raw(w io.Writer) io.Writer {
	if g, ok := w.(*guard); ok {
		return g.w
	}
	return w
}

type guard struct {
	w io.Writer
	// cut is the start of a character that the last Write ended in.
	cut []byte
}

func (g *guard) Write(p []byte) (int, error) {
	b := append(g.cut, p...)
	end := len(b)
	for i := 1; i < utf8.UTFMax && i <= len(b); i++ {
		if tail := b[len(b)-i:]; utf8.RuneStart(tail[0]) {
			if !utf8.FullRune(tail) {
				end -= i
			}
			break
		}
	}
	g.cut = append([]byte(nil), b[end:]...)
	if _, err := io.WriteString(g.w, Visible(string(b[:end]))); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Visible is s with its control characters shown: ^[ for ESC and the like, and
// \u009b for a C1 or bidirectional one, which JSON reads as the same character.
// Tabs and line ends stay.
func Visible(s string) string {
	var b strings.Builder
	for i, r := range s {
		switch {
		case r == '\t', r == '\n', r == '\r' && strings.HasPrefix(s[i:], "\r\n"):
			b.WriteRune(r)
		case r < 0x20, r == 0x7f:
			b.WriteByte('^')
			b.WriteRune(r ^ 0x40)
		case unicode.IsControl(r):
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	return VisibleBidi(b.String())
}

var bidi = func() *strings.Replacer {
	var pairs []string
	for _, r := range "\u061c\u200e\u200f\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069" {
		pairs = append(pairs, string(r), fmt.Sprintf(`\u%04x`, r))
	}
	return strings.NewReplacer(pairs...)
}()

// VisibleBidi is s with only its bidirectional control characters shown, which
// can make text read in another order than it has.
func VisibleBidi(s string) string { return bidi.Replace(s) }
