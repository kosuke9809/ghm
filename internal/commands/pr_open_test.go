package commands_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

func TestPROpenOpensTheBrowser(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"number", []string{"7"}, "https://github.com/o/r/pull/7"},
		{"URL of another repository", []string{"https://github.com/up/other/pull/9/files"}, "https://github.com/up/other/pull/9"},
		{"current branch", nil, "https://github.com/o/r/pull/6"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t, []string{"checkout", "-q", "-b", "feat/y"})
			api := prAPI(t, `[{"number":6,"state":"OPEN"}]`, "null")
			var opened []string

			got := run(t, opts{api: api.Server, browse: func(u string) error { opened = append(opened, u); return nil }},
				append([]string{"pr", "open"}, tt.args...)...)

			if got.code != output.OK || got.stdout != "" || !reflect.DeepEqual(opened, []string{tt.want}) {
				t.Errorf("got %d %q, opened %v, want %s", got.code, got.stderr, opened, tt.want)
			}
		})
	}
}

func TestPROpenFailsWhenTheBrowserDoes(t *testing.T) {
	githubRepo(t)

	got := run(t, opts{browse: func(string) error { return errors.New("no browser here") }}, "pr", "open", "7")

	if got.code != output.Unexpected || !strings.Contains(got.stderr, "https://github.com/o/r/pull/7") || !strings.Contains(got.stderr, "no browser here") {
		t.Errorf("got %d %q, want 1, the URL and the reason", got.code, got.stderr)
	}
}
