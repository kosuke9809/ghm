package commands_test

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

func checkRun(name, status, conclusion string, required bool, startedAt string) string {
	return fmt.Sprintf(`{"__typename":"CheckRun","name":%q,"status":%q,"conclusion":%q,"startedAt":%q,"completedAt":null,`+
		`"detailsUrl":"https://ci.example/%s","checkSuite":{"workflowRun":{"event":"pull_request","workflow":{"name":"CI"}}},"isRequired":%t}`,
		name, status, conclusion, startedAt, name, required)
}

func commitStatus(context, state string, required bool) string {
	return fmt.Sprintf(`{"__typename":"StatusContext","context":%q,"state":%q,"targetUrl":"https://status.example/%s",`+
		`"description":"from %s","createdAt":"2026-01-01T00:05:00Z","isRequired":%t}`, context, state, context, context, required)
}

// checksAPI answers the head commit's check contexts from contexts, and the
// lookup of pull requests by head branch with pull request 7.
func checksAPI(t *testing.T, contexts ...string) *fakeGraphQL {
	return graphQL(t, func(c gqlCall) string {
		if strings.Contains(c.Query, "pullRequests(headRefName:") {
			return data(`{"repository":{"pullRequests":{"nodes":[{"number":7,"state":"OPEN"}]}}}`)
		}
		return data(`{"repository":{"pullRequest":{"commits":{"nodes":[{"commit":{"statusCheckRollup":{"contexts":` +
			page(contexts, c.Variables) + `}}}]}}}}`)
	})
}

type checkRowJSON struct{ Name, State, Bucket string }

func TestCIStatusExitCodes(t *testing.T) {
	const started = "2026-01-01T00:00:00Z"
	tests := []struct {
		name     string
		contexts []string
		code     output.ExitCode
		kind     string
	}{
		{"all passed or skipped", []string{checkRun("test", "COMPLETED", "SUCCESS", true, started), checkRun("docs", "COMPLETED", "SKIPPED", false, started),
			commitStatus("cla", "SUCCESS", false)}, output.OK, ""},
		{"no checks", nil, output.OK, ""},
		{"a failure", []string{checkRun("test", "COMPLETED", "FAILURE", true, started), checkRun("lint", "IN_PROGRESS", "", false, started)}, output.CIFailed, "ci_failed"},
		{"a failed status", []string{checkRun("test", "COMPLETED", "SUCCESS", true, started), commitStatus("cla", "ERROR", false)}, output.CIFailed, "ci_failed"},
		{"a cancellation", []string{checkRun("test", "COMPLETED", "CANCELLED", true, started)}, output.CIFailed, "ci_failed"},
		{"still pending", []string{checkRun("test", "COMPLETED", "SUCCESS", true, started), checkRun("lint", "QUEUED", "", false, started),
			commitStatus("cla", "PENDING", false)}, output.Pending, "pending"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			api := checksAPI(t, tt.contexts...)

			got := run(t, opts{api: api.Server}, "ci", "status", "7", "--json", "name,bucket")

			if got.code != tt.code {
				t.Fatalf("got %d %q, want %d", got.code, got.stderr, tt.code)
			}
			if rows := decode[[]checkRowJSON](t, got.stdout); len(rows) != len(tt.contexts) {
				t.Errorf("got %d rows, want %d: %s", len(rows), len(tt.contexts), got.stdout)
			}
			if tt.code == output.OK {
				if got.stderr != "" {
					t.Errorf("stderr = %q", got.stderr)
				}
				return
			}
			if e := jsonError(t, got.stderr); e["kind"] != tt.kind || e["code"] != float64(tt.code) {
				t.Errorf("error = %v", e)
			}
		})
	}
}

func TestCIStatusPendingHintsWaitCI(t *testing.T) {
	githubRepo(t)
	api := checksAPI(t, checkRun("lint", "IN_PROGRESS", "", false, "2026-01-01T00:00:00Z"))

	got := run(t, opts{api: api.Server}, "ci", "status", "7")

	if got.code != output.Pending || !strings.Contains(got.stderr, "hint: use `ghm wait ci` to wait") {
		t.Errorf("got %d %q", got.code, got.stderr)
	}
}

func TestCIStatusRequiredShowsAndJudgesOnlyRequiredChecks(t *testing.T) {
	githubRepo(t)
	api := checksAPI(t,
		checkRun("test", "COMPLETED", "SUCCESS", true, "2026-01-01T00:00:00Z"),
		checkRun("flaky", "COMPLETED", "FAILURE", false, "2026-01-01T00:00:00Z"),
		commitStatus("cla", "SUCCESS", true),
	)

	all := run(t, opts{api: api.Server}, "ci", "status", "7", "--json", "name")
	required := run(t, opts{api: api.Server}, "ci", "status", "7", "--required", "--json", "name")

	if all.code != output.CIFailed {
		t.Errorf("without --required: got %d, want 8", all.code)
	}
	var names []string
	for _, row := range decode[[]checkRowJSON](t, required.stdout) {
		names = append(names, row.Name)
	}
	slices.Sort(names)
	if required.code != output.OK || !reflect.DeepEqual(names, []string{"cla", "test"}) {
		t.Errorf("with --required: got %d %v", required.code, names)
	}
	call := api.Calls()[0]
	if !strings.Contains(call.Query, "isRequired(pullRequestNumber:$number)") || call.Variables["number"] != 7.0 {
		t.Errorf("call = %v", call)
	}
}

func TestCIStatusJSONHasGHPRChecksShapes(t *testing.T) {
	githubRepo(t)
	api := checksAPI(t,
		`{"__typename":"CheckRun","name":"test","status":"COMPLETED","conclusion":"SUCCESS","startedAt":"2026-01-01T00:00:00Z",`+
			`"completedAt":"2026-01-01T00:01:00Z","detailsUrl":"https://ci.example/test",`+
			`"checkSuite":{"workflowRun":{"event":"pull_request","workflow":{"name":"CI"}}},"isRequired":true}`,
		commitStatus("cla", "SUCCESS", false),
	)

	got := run(t, opts{api: api.Server}, "pr", "checks", "7", "--json")

	want := []any{
		map[string]any{"name": "test", "state": "SUCCESS", "bucket": "pass", "link": "https://ci.example/test", "workflow": "CI",
			"description": "", "startedAt": "2026-01-01T00:00:00Z", "completedAt": "2026-01-01T00:01:00Z", "event": "pull_request"},
		map[string]any{"name": "cla", "state": "SUCCESS", "bucket": "pass", "link": "https://status.example/cla", "workflow": "",
			"description": "from cla", "startedAt": "0001-01-01T00:00:00Z", "completedAt": "0001-01-01T00:00:00Z", "event": ""},
	}
	if rows := decode[[]any](t, got.stdout); !reflect.DeepEqual(rows, want) {
		t.Errorf("got  %v\nwant %v", rows, want)
	}
}

func TestCIStatusKeepsTheLatestRunOfEachCheck(t *testing.T) {
	githubRepo(t)
	api := checksAPI(t,
		checkRun("test", "COMPLETED", "FAILURE", true, "2026-01-01T00:00:00Z"),
		checkRun("test", "COMPLETED", "SUCCESS", true, "2026-01-01T01:00:00Z"),
	)

	got := run(t, opts{api: api.Server}, "ci", "status", "7", "--json", "name,state")

	rows := decode[[]checkRowJSON](t, got.stdout)
	if got.code != output.OK || len(rows) != 1 || rows[0].State != "SUCCESS" {
		t.Errorf("got %d %v", got.code, rows)
	}
}

func TestCIStatusPaginatesChecks(t *testing.T) {
	githubRepo(t)
	var contexts []string
	for i := range 150 {
		contexts = append(contexts, checkRun(fmt.Sprintf("job-%d", i), "COMPLETED", "SUCCESS", false, "2026-01-01T00:00:00Z"))
	}
	api := checksAPI(t, contexts...)

	got := run(t, opts{api: api.Server}, "ci", "status", "7", "--json", "name")

	if rows := decode[[]checkRowJSON](t, got.stdout); got.code != output.OK || len(rows) != 150 {
		t.Fatalf("got %d with %d rows", got.code, len(rows))
	}
	var pages [][]any
	for _, c := range api.Calls() {
		pages = append(pages, []any{c.Variables["first"], c.Variables["after"]})
	}
	if want := [][]any{{100.0, nil}, {100.0, "100"}}; !reflect.DeepEqual(pages, want) {
		t.Errorf("pages (first, after) = %v, want %v", pages, want)
	}
}

func TestPRChecksIsCIStatusForTheCurrentBranch(t *testing.T) {
	githubRepo(t, []string{"checkout", "-q", "-b", "feat/x"})
	api := checksAPI(t, checkRun("test", "COMPLETED", "SUCCESS", true, "2026-01-01T00:00:00Z"))

	alias := run(t, opts{api: api.Server}, "pr", "checks")
	status := run(t, opts{api: api.Server}, "ci", "status")

	if alias != status || alias.code != output.OK {
		t.Errorf("pr checks = %+v, ci status = %+v", alias, status)
	}
	for _, line := range []string{`NAME\s+BUCKET\s+WORKFLOW\s+LINK$`, `test\s+pass\s+CI\s+https://ci.example/test$`} {
		if !matches(line, alias.stdout) {
			t.Errorf("stdout lacks %q:\n%s", line, alias.stdout)
		}
	}
	calls := api.Calls()
	if len(calls) != 4 || calls[0].Variables["head"] != "feat/x" || calls[1].Variables["number"] != 7.0 {
		t.Errorf("calls = %v", calls)
	}
}
