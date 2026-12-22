package output_test

import (
	"bytes"
	"testing"
	"time"

	"github.com/kosuke9809/ghm/internal/output"
)

// tableOf prints one row, whose cells are pairs of a column's name and value,
// at a terminal that is width columns wide.
func tableOf(t *testing.T, width int, pairs ...string) string {
	t.Helper()
	var fields []output.Field[struct{}]
	for i := 0; i < len(pairs); i += 2 {
		fields = append(fields, output.Field[struct{}]{Name: pairs[i], Table: true, Spare: pairs[i] == "link", Get: func(struct{}) any { return pairs[i+1] }})
	}
	var out bytes.Buffer
	io := output.IO{Out: &out, Terminal: true, Width: func() (int, bool) { return width, true },
		Now: func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }}
	if err := output.Table(io, fields, []struct{}{{}}, ""); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestTableFitsTheTerminal(t *testing.T) {
	const link = "https://github.com/o/r/actions/runs/1/job/2"
	for name, tt := range map[string]struct {
		width int
		pairs []string
		want  string
	}{
		"wide enough": {34, []string{"number", "7", "title", "a title of 24 characters"},
			"NUMBER  TITLE\n7       a title of 24 characters\n"},
		"the title gives way": {30, []string{"title", "a title of 24 characters", "state", "OPEN"},
			"TITLE                    STATE\na title of 24 characte…  OPEN\n"},
		"a Japanese title": {28, []string{"title", "端末のときだけ見た目を変える", "state", "OPEN"},
			"TITLE                  STATE\n端末のときだけ見た目…  OPEN\n"},
		"a link goes as a whole": {40, []string{"name", "test", "link", link},
			"NAME\ntest\n"},
		"what is there to copy stays": {20, []string{"id", "PRRT_kwDOABCDEF012345678", "body", "Please fix this"},
			"ID                        BODY\nPRRT_kwDOABCDEF012345678  Please …\n"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := tableOf(t, tt.width, tt.pairs...); got != tt.want {
				t.Errorf("got\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

func TestTableShowsHowLongAgoATimeWas(t *testing.T) {
	for at, want := range map[string]string{
		"2026-01-01T00:00:05Z": "just now",
		"2025-12-31T23:59:01Z": "just now",
		"2025-12-31T23:59:00Z": "1 minute ago",
		"2025-12-31T21:00:00Z": "3 hours ago",
		"2025-12-31T00:00:00Z": "1 day ago",
		"2025-11-01T00:00:00Z": "2 months ago",
		"2020-01-01T00:00:00Z": "6 years ago",
		"":                     "",
	} {
		if got := tableOf(t, 80, "updatedAt", at); got != "UPDATEDAT\n"+want+"\n" {
			t.Errorf("%s got %q, want %q", at, got, want)
		}
	}
}
