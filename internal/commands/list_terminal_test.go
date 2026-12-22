package commands_test

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

func TestAnEmptyListSaysSoAtATerminalOnly(t *testing.T) {
	githubRepo(t)
	issues, prs := issuesAPI(t, nil, nil, "").Server, pullRequestsAPI(t, nil, nil).Server
	threads, checks := threadsAPI(t).Server, checksAPI(t).Server
	found := searchAPI(t, 0).Server
	runs := restAPI(t, map[string]route{"GET /repos/o/r/actions/runs": reply(200, `{"total_count":0,"workflow_runs":[]}`)}).Server
	for _, tt := range []struct {
		api  *httptest.Server
		args string
		want string
	}{
		{issues, "issue list", "No open issues in o/r"},
		{issues, "issue list --state all --label bug", "No issues in o/r match these filters"},
		{prs, "pr list", "No open pull requests in o/r"},
		{prs, "pr list --state merged --base main", "No merged pull requests in o/r match these filters"},
		{threads, "review comments 7", "No unresolved review threads on #7"},
		{threads, "review comments 7 --all", "No review threads on #7"},
		{checks, "ci status 7", "No checks on #7"},
		{checks, "ci status 7 --required", "No required checks on #7"},
		{runs, "run list", "No runs in o/r"},
		{runs, "run list --branch b", "No runs in o/r match these filters"},
		{found, "search prs x", "No pull requests match this search"},
		{found, "search issues x", "No issues match this search"},
		{found, "search issues x --include-prs", "No issues and pull requests match this search"},
		{found, "search code x", "No files match this search"},
	} {
		t.Run(tt.args, func(t *testing.T) {
			args := strings.Fields(tt.args)

			terminal := run(t, opts{api: tt.api, terminal: true}, args...)
			pipe := run(t, opts{api: tt.api}, args...)

			if terminal.stdout != tt.want+"\n" || terminal.code != output.OK {
				t.Errorf("terminal got %d %q %s, want %q", terminal.code, terminal.stdout, terminal.stderr, tt.want)
			}
			if strings.Contains(pipe.stdout, "No ") || pipe.stdout == "" {
				t.Errorf("a pipe got %q", pipe.stdout)
			}
		})
	}
}

func TestAListShowsHowLongAgoAtATerminalOnly(t *testing.T) {
	githubRepo(t)
	api := issuesAPI(t, []string{`{"number":1,"title":"A","state":"OPEN","updatedAt":"2025-12-29T00:00:00Z","labels":{"nodes":[]},"assignees":{"nodes":[]}}`}, nil, "").Server

	terminal := run(t, opts{api: api, clock: &fakeClock{}, terminal: true}, "issue", "list")
	asJSON := run(t, opts{api: api, clock: &fakeClock{}, terminal: true}, "issue", "list", "--json", "updatedAt")
	pipe := run(t, opts{api: api, clock: &fakeClock{}}, "issue", "list")

	if !strings.Contains(terminal.stdout, "  3 days ago\n") {
		t.Errorf("terminal got %q", terminal.stdout)
	}
	for _, got := range []result{asJSON, pipe} {
		if !strings.Contains(got.stdout, "2025-12-29T00:00:00Z") {
			t.Errorf("got %q", got.stdout)
		}
	}
}
