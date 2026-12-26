package output

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/mattn/go-runewidth"
)

// Table prints the table fields of rows as aligned columns under a header. A
// terminal gets them cut to its width, with times as how long ago they were,
// and empty in place of a table without rows.
func Table[T any](io IO, fields []Field[T], rows []T, empty string) error {
	if io.Terminal && len(rows) == 0 && empty != "" {
		_, err := fmt.Fprintln(io.Out, empty)
		return err
	}
	var names, header []string
	var spare []bool
	for _, f := range fields {
		if f.Table {
			spare = append(spare, f.Spare)
			names = append(names, f.Name)
			header = append(header, strings.ToUpper(f.Name))
		}
	}
	lines := [][]string{header}
	for _, row := range rows {
		var cells []string
		for _, f := range fields {
			if f.Table {
				cell := text(f.Get(row))
				if io.Terminal && io.Now != nil && strings.HasSuffix(f.Name, "At") {
					cell = ago(io.Now(), cell)
				}
				if io.Terminal {
					// Showing what the guard would show changes how wide it is.
					cell = Visible(cell)
				}
				cells = append(cells, cell)
			}
		}
		lines = append(lines, cells)
	}
	if io.Terminal {
		return alignColumns(io, names, spare, lines)
	}
	tw := tabwriter.NewWriter(io.Out, 0, 0, 2, ' ', 0)
	for _, cells := range lines {
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	return tw.Flush()
}

// alignColumns is tabwriter for a terminal, where a Japanese character or an
// emoji takes two columns. tabwriter counts it as one, and scripts may rely on
// the spaces that gives, so only a terminal gets this.
func alignColumns(out IO, names []string, spare []bool, lines [][]string) error {
	widths := make([]int, len(names))
	for _, cells := range lines {
		for i, cell := range cells {
			widths[i] = max(widths[i], runewidth.StringWidth(cell))
		}
	}
	if out.Width != nil {
		if width, ok := out.Width(); ok {
			widths = fit(names, spare, widths, width)
		}
	}
	var b strings.Builder
	for row, cells := range lines {
		pad := 0
		for i, cell := range cells {
			if widths[i] == 0 {
				continue
			}
			cell = runewidth.Truncate(cell, widths[i], "…")
			b.WriteString(strings.Repeat(" ", pad))
			pad = widths[i] - runewidth.StringWidth(cell) + columnGap
			if out.Color && row > 0 && slices.Contains(outcomes, names[i]) {
				cell = Paint(cell)
			}
			b.WriteString(cell)
		}
		b.WriteByte('\n')
	}
	_, err := io.WriteString(Raw(out.Out), b.String())
	return err
}

const columnGap = 2

// cutColumns hold text that still says something when its end is missing. Every
// other column, such as an ID, is there to be copied and stays whole.
var cutColumns = []string{"title", "displayTitle", "body", "labels", "match", "name", "workflow", "workflowName", "headBranch"}

// fit is widths made to fit into width, where 0 leaves a column out. When even
// that is too wide the lines wrap, as they would without it.
func fit(names []string, spare []bool, widths []int, width int) []int {
	const readable, least = 20, 8
	if fitted, ok := shrink(names, widths, width, readable); ok {
		return fitted
	}
	widths = slices.Clone(widths)
	for i := range widths {
		if spare[i] {
			widths[i] = 0
		}
	}
	if fitted, ok := shrink(names, widths, width, readable); ok {
		return fitted
	}
	fitted, _ := shrink(names, widths, width, least)
	return fitted
}

// shrink takes from the widest column that can be cut until all fit into
// width, or every such column is down to least.
func shrink(names []string, widths []int, width, least int) (fitted []int, ok bool) {
	fitted = slices.Clone(widths)
	total := -columnGap
	for _, w := range fitted {
		if w > 0 {
			total += w + columnGap
		}
	}
	for ; total > width; total-- {
		widest := -1
		for i, w := range fitted {
			if w > least && slices.Contains(cutColumns, names[i]) && (widest < 0 || w > fitted[widest]) {
				widest = i
			}
		}
		if widest < 0 {
			return fitted, false
		}
		fitted[widest]--
	}
	return fitted, true
}

// ago is how long before now the RFC 3339 time s was, or s when it is none.
func ago(now time.Time, s string) string {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return s
	}
	const day = 24 * time.Hour
	d := now.Sub(t)
	for _, unit := range []struct {
		name string
		size time.Duration
	}{{"year", 365 * day}, {"month", 30 * day}, {"day", day}, {"hour", time.Hour}, {"minute", time.Minute}} {
		switch n := int(d / unit.size); {
		case n == 1:
			return "1 " + unit.name + " ago"
		case n > 1:
			return fmt.Sprintf("%d %ss ago", n, unit.name)
		}
	}
	return "just now"
}

// Ago is how long before now t was, such as 3 days ago.
func Ago(now, t time.Time) string { return ago(now, t.Format(time.RFC3339)) }
