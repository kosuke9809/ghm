package output

import (
	"strings"
	"unicode"
)

// OneLine is s on one line, for text that someone else wrote and that a person
// decides on. A control character could move the cursor and write over what is
// around s, and a bidirectional one could show it in another order, so each
// becomes a space.
func OneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Bidi_Control, unicode.Zl, unicode.Zp) {
			return ' '
		}
		return r
	}, s)
}
