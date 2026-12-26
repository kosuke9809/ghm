package issues

import (
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// editor is the text of a comment, split where the cursor is.
type editor struct{ before, after string }

func (e *editor) text() string { return e.before + e.after }

func (e *editor) insert(s string) { e.before += typable(s) }

// press reports whether it changed the text.
func (e *editor) press(key, text string, width int) bool {
	old := e.text()
	line := e.before[strings.LastIndexByte(e.before, '\n')+1:]
	switch key {
	case "enter":
		e.insert("\n")
	case "tab":
		e.insert("\t")
	case "backspace":
		e.before = e.before[:len(e.before)-len(lastCluster(e.before))]
	case "delete":
		e.after = e.after[len(firstCluster(e.after)):]
	case "ctrl+w", "alt+backspace":
		kept := strings.TrimRightFunc(e.before, unicode.IsSpace)
		e.before = strings.TrimRightFunc(kept, func(r rune) bool { return !unicode.IsSpace(r) })
	case "ctrl+u":
		e.before = strings.TrimSuffix(e.before, line)
	case "ctrl+k":
		rest, _, _ := strings.Cut(e.after, "\n")
		e.after = e.after[len(rest):]
	case "left", "ctrl+b":
		e.put(len(e.before) - len(lastCluster(e.before)))
	case "right", "ctrl+f":
		e.put(len(e.before) + len(firstCluster(e.after)))
	case "home", "ctrl+a":
		e.put(len(e.before) - len(line))
	case "end", "ctrl+e":
		rest, _, _ := strings.Cut(e.after, "\n")
		e.put(len(e.before) + len(rest))
	case "up", "ctrl+p":
		e.climb(-1, width)
	case "down", "ctrl+n":
		e.climb(1, width)
	default:
		e.insert(text)
	}
	return e.text() != old
}

func (e *editor) put(at int) {
	text := e.text()
	e.before, e.after = text[:at], text[at:]
}

// climb moves the cursor by rows as they are on screen.
func (e *editor) climb(by, width int) {
	rows, x, y := e.rows(width)
	y += by
	if y < 0 || y >= len(rows) {
		return
	}
	at := 0
	for _, row := range rows[:y] {
		at += len(row)
	}
	row := rows[y]
	if y < len(rows)-1 {
		// After the last character of a row the cursor is on the next one.
		row = strings.TrimSuffix(row, lastCluster(row))
	}
	for used := 0; row != ""; {
		c := firstCluster(row)
		if used += cells(c); used > x {
			break
		}
		at += len(c)
		row = row[len(c):]
	}
	e.put(at)
}

// rows breaks the text for width, after a space where there is one. Together
// the rows are the whole text. x and y are where the cursor is.
func (e *editor) rows(width int) (rows []string, x, y int) {
	text := e.text()
	start, space, used := 0, 0, 0
	for at := 0; at < len(text); {
		c := firstCluster(text[at:])
		// The cursor needs a cell after the last character too.
		if used+cells(c) >= width && at > start && c != "\n" {
			end := at
			if space > start {
				end = space
			}
			rows = append(rows, text[start:end])
			start, used = end, 0
			for rest := text[end:at]; rest != ""; {
				r := firstCluster(rest)
				used += cells(r)
				rest = rest[len(r):]
			}
			continue
		}
		at += len(c)
		used += cells(c)
		switch c {
		case "\n":
			rows = append(rows, text[start:at])
			start, used = at, 0
		case " ":
			space = at
		}
	}
	rows = append(rows, text[start:])
	at := len(e.before)
	for y < len(rows)-1 && at >= len(rows[y]) {
		at -= len(rows[y])
		y++
	}
	for rest := rows[y][:at]; rest != ""; {
		c := firstCluster(rest)
		x += cells(c)
		rest = rest[len(c):]
	}
	return rows, x, y
}

func firstCluster(s string) string {
	c, _ := ansi.FirstGraphemeCluster(s, ansi.GraphemeWidth)
	return c
}

func lastCluster(s string) string {
	// A cluster does not reach over the end of a line.
	rest := s[strings.LastIndexByte(strings.TrimSuffix(s, "\n"), '\n')+1:]
	last := ""
	for rest != "" {
		last = firstCluster(rest)
		rest = rest[len(last):]
	}
	return last
}

// cells is how wide a cluster of a draft is on screen.
func cells(c string) int { return ansi.StringWidth(clean(strings.TrimSuffix(c, "\n"))) }

// typable is s with the line ends of Unix, and without the control characters
// that a paste or a file can bring.
func typable(s string) string {
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(s)
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s)
}

// lines are the rows around the cursor that fit into room, and where the
// cursor is in them.
func (e *editor) lines(width, room int) (lines []string, x, y int) {
	rows, x, y := e.rows(width)
	from := max(min(y-room/2, len(rows)-room), 0)
	for _, row := range rows[from:min(from+room, len(rows))] {
		lines = append(lines, clean(strings.TrimSuffix(row, "\n")))
	}
	return lines, x, y - from
}
