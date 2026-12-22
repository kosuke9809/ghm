package output_test

import (
	"bytes"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/output"
)

type row struct {
	name string
	n    int
	tags []string
}

var rowFields = []output.Field[row]{
	{Name: "name", Get: func(r row) any { return r.name }, Table: true},
	{Name: "n", Get: func(r row) any { return r.n }, Table: true},
	{Name: "tags", Get: func(r row) any { return r.tags }},
}

type listRun struct {
	stdout     string
	positional []string
	err        error
}

// runList runs a command that prints two rows and accepts the positional
// arguments that args allows, rewriting the command line as ghm does.
func runList(t *testing.T, args cobra.PositionalArgs, cmdline ...string) listRun {
	t.Helper()
	var out bytes.Buffer
	var got listRun
	cmd := &cobra.Command{Use: "list", Args: args, SilenceErrors: true, SilenceUsage: true}
	l := output.BindList(cmd, rowFields)
	cmd.RunE = func(_ *cobra.Command, positional []string) error {
		got.positional = positional
		return l.Print(output.IO{Out: &out}, []row{{"a", 1, []string{"x"}}, {"b<c>", 2, []string{}}})
	}
	cmd.SetArgs(output.JSONArgs(cmd, cmdline))
	got.err = cmd.Execute()
	got.stdout = out.String()
	return got
}

func TestListPrintsTableColumns(t *testing.T) {
	got := runList(t, cobra.NoArgs)

	if want := "NAME  N\na     1\nb<c>  2\n"; got.stdout != want || got.err != nil {
		t.Errorf("got %q, %v, want %q", got.stdout, got.err, want)
	}
}

func TestTableAlignsWideCharactersAtATerminal(t *testing.T) {
	rows := []row{{name: "仕様: 共通の約束", n: 1}, {name: "👩‍💻 dev", n: 22}, {name: "ascii", n: 333}}
	var terminal, pipe bytes.Buffer

	if err := errors.Join(output.Table(output.IO{Out: &terminal, Terminal: true}, rowFields, rows, ""),
		output.Table(output.IO{Out: &pipe}, rowFields, rows, "")); err != nil {
		t.Fatal(err)
	}

	want := "NAME              N\n仕様: 共通の約束  1\n👩‍💻 dev            22\nascii             333\n"
	if terminal.String() != want {
		t.Errorf("terminal:\n%s\nwant:\n%s", terminal.String(), want)
	}
	if first := strings.Split(pipe.String(), "\n")[1]; first != "仕様: 共通の約束  1" {
		t.Errorf("a pipe got %q", first)
	}
}

func TestTableKeepsOneRowOnOneLineAndInItsColumns(t *testing.T) {
	var out bytes.Buffer

	err := output.Table(output.IO{Out: &out}, rowFields, []row{{name: "a\tb\x1b[31m red\r\nsecond line", n: 1}}, "")

	if want := "NAME            N\na b [31m red …  1\n"; out.String() != want || err != nil {
		t.Errorf("got %q, %v, want %q", out.String(), err, want)
	}
}

func TestListJSONSelectsFields(t *testing.T) {
	all := `[{"name":"a","n":1,"tags":["x"]},{"name":"b<c>","n":2,"tags":[]}]` + "\n"
	tests := []struct {
		name       string
		args       cobra.PositionalArgs
		cmdline    []string
		stdout     string
		positional []string
	}{
		{"bare", cobra.NoArgs, []string{"--json"}, all, nil},
		{"space form", cobra.MaximumNArgs(1), []string{"--json", "n,name"}, `[{"name":"a","n":1},{"name":"b<c>","n":2}]` + "\n", nil},
		{"equals form", cobra.NoArgs, []string{"--json=tags"}, `[{"tags":["x"]},{"tags":[]}]` + "\n", nil},
		{"positional kept", cobra.MaximumNArgs(1), []string{"--json", "123"}, all, []string{"123"}},
		{"before another flag", cobra.NoArgs, []string{"--json", "--jq", ".[0].n"}, "1\n", nil},
		{"jq strings raw", cobra.NoArgs, []string{"--jq", ".[].name", "--json"}, "a\nb<c>\n", nil},
		{"jq object", cobra.NoArgs, []string{"--json", "name", "--jq", ".[0]"}, `{"name":"a"}` + "\n", nil},
		{"after --", cobra.ArbitraryArgs, []string{"--json", "--", "--json", "n"}, all, []string{"--json", "n"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := runList(t, tt.args, tt.cmdline...)

			if got.err != nil {
				t.Fatal(got.err)
			}
			if got.stdout != tt.stdout {
				t.Errorf("stdout = %q, want %q", got.stdout, tt.stdout)
			}
			if !slices.Equal(got.positional, tt.positional) {
				t.Errorf("positional = %q, want %q", got.positional, tt.positional)
			}
		})
	}
}

func TestListUsageErrors(t *testing.T) {
	tests := []struct {
		name    string
		cmdline []string
		extra   map[string]any
	}{
		{"unknown field", []string{"--json=name,bogus"}, map[string]any{"available_fields": []string{"name", "n", "tags"}}},
		{"unknown field, space form", []string{"--json", "bogus"}, map[string]any{"available_fields": []string{"name", "n", "tags"}}},
		{"jq without json", []string{"--jq", "."}, nil},
		{"jq runtime error", []string{"--json", "--jq", ".foo"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := runList(t, cobra.NoArgs, tt.cmdline...)

			e, ok := errors.AsType[*output.Error](got.err)
			if !ok || e.Code != output.Usage {
				t.Fatalf("err = %v, want a usage error", got.err)
			}
			if !reflect.DeepEqual(e.Extra, tt.extra) {
				t.Errorf("extra = %v, want %v", e.Extra, tt.extra)
			}
		})
	}
}

func TestListRejectsAnUnknownFieldWhereArgumentsAreAllowed(t *testing.T) {
	got := runList(t, cobra.ArbitraryArgs, "--json", "name,bogus", "keyword")

	e, ok := errors.AsType[*output.Error](got.err)
	if !ok || e.Code != output.Usage || e.Extra["available_fields"] == nil {
		t.Errorf("err = %v with arguments %q, want the unknown field", got.err, got.positional)
	}
}

func TestWantsJSON(t *testing.T) {
	tests := map[string]struct {
		args []string
		want bool
	}{
		"bare":            {[]string{"doctor", "--json"}, true},
		"with fields":     {[]string{"--json=check"}, true},
		"absent":          {[]string{"doctor", "--jsonx"}, false},
		"after separator": {[]string{"--", "--json"}, false},
	}
	for name, tt := range tests {
		if got := output.WantsJSON(tt.args); got != tt.want {
			t.Errorf("%s: WantsJSON(%q) = %v, want %v", name, tt.args, got, tt.want)
		}
	}
}
