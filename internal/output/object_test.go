package output_test

import (
	"bytes"
	"testing"

	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/output"
)

type item struct {
	title    string
	closedAt *string
	body     string
}

var itemFields = []output.Field[item]{
	{Name: "title", Get: func(i item) any { return i.title }, Table: true},
	{Name: "closedAt", Get: func(i item) any { return i.closedAt }, Table: true},
	{Name: "body", Get: func(i item) any { return i.body }, Table: true},
	{Name: "hidden", Get: func(item) any { return 1 }},
}

func runObject(t *testing.T, v item, cmdline ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := &cobra.Command{Use: "view", Args: cobra.MaximumNArgs(1), SilenceErrors: true, SilenceUsage: true}
	o := output.BindObject(cmd, itemFields)
	cmd.RunE = func(*cobra.Command, []string) error { return o.Print(output.IO{Out: &out}, v) }
	cmd.SetArgs(output.JSONArgs(cmd, cmdline))
	err := cmd.Execute()
	return out.String(), err
}

func TestObjectForHumansShowsTableFieldsAsLines(t *testing.T) {
	closed := "2026-01-02T03:04:05Z"
	tests := map[string]struct {
		v    item
		want string
	}{
		"nil pointer is empty":   {item{"t", nil, "b"}, "title:\tt\nclosedAt:\t\nbody:\tb\n"},
		"pointer shows value":    {item{"t", &closed, "b"}, "title:\tt\nclosedAt:\t" + closed + "\nbody:\tb\n"},
		"text stops at its line": {item{"t", nil, "first\nsecond"}, "title:\tt\nclosedAt:\t\nbody:\tfirst …\n"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := runObject(t, tt.v)

			if got != tt.want || err != nil {
				t.Errorf("got %q, %v, want %q", got, err, tt.want)
			}
		})
	}
}

func TestObjectJSONIsOneObject(t *testing.T) {
	v := item{"t", nil, "first\nsecond"}
	tests := map[string]struct {
		cmdline []string
		want    string
	}{
		"bare":       {[]string{"--json"}, `{"title":"t","closedAt":null,"body":"first\nsecond","hidden":1}` + "\n"},
		"selected":   {[]string{"--json", "hidden,title"}, `{"title":"t","hidden":1}` + "\n"},
		"jq":         {[]string{"--json", "--jq", ".title"}, "t\n"},
		"positional": {[]string{"--json", "7"}, `{"title":"t","closedAt":null,"body":"first\nsecond","hidden":1}` + "\n"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := runObject(t, v, tt.cmdline...)

			if got != tt.want || err != nil {
				t.Errorf("got %q, %v, want %q", got, err, tt.want)
			}
		})
	}
}
