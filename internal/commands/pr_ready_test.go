package commands_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

const draftPRURL = "https://github.com/o/r/pull/7"

func draftNode(state string, draft bool) string {
	return fmt.Sprintf(`{"id":"PR_7","number":7,"title":"Seven","url":%q,"state":%q,"isDraft":%t}`, draftPRURL, state, draft)
}

// draftAPI has pull request 7, which is pr, and answers a mutation with
// changed. A plan without drafts has draftsAllowed unset.
func draftAPI(t *testing.T, pr string, draftsAllowed bool, changed string) *fakeREST {
	return restAPI(t, map[string]route{"POST /graphql": func(c restCall) (int, string) {
		if isMutation(c) {
			return 200, changed
		}
		return 200, data(fmt.Sprintf(`{"repository":{"planFeatures":{"draftPullRequests":%t},"pullRequest":%s}}`, draftsAllowed, pr))
	}})
}

func changedTo(pr string) string { return data(`{"changed":{"pullRequest":` + pr + `}}`) }

// draftChanges are the mutations sent, as "FIELD ID".
func draftChanges(t *testing.T, f *fakeREST) []string {
	t.Helper()
	var sent []string
	for _, c := range f.Calls() {
		if !isMutation(c) {
			continue
		}
		call := decode[gqlCall](t, c.Body)
		for _, field := range []string{"markPullRequestReadyForReview", "convertPullRequestToDraft"} {
			if strings.Contains(call.Query, field+"(") {
				sent = append(sent, fmt.Sprintf("%s %v", field, call.Variables["id"]))
			}
		}
	}
	return sent
}

func TestPRReadyChangesTheDraftState(t *testing.T) {
	tests := []struct {
		name  string
		args  []string
		draft bool
		sent  string
	}{
		{"ready", nil, true, "markPullRequestReadyForReview PR_7"},
		{"--undo", []string{"--undo"}, false, "convertPullRequestToDraft PR_7"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			before, after := draftNode("OPEN", tt.draft), draftNode("OPEN", !tt.draft)
			api := draftAPI(t, before, true, changedTo(after))

			got := run(t, opts{api: api.Server}, append([]string{"pr", "ready", "7", "--json", "number,isDraft"}, tt.args...)...)

			if want := fmt.Sprintf(`{"number":7,"isDraft":%t}`+"\n", !tt.draft); got.code != output.OK || got.stdout != want {
				t.Errorf("got %d %q %q, want %q", got.code, got.stdout, got.stderr, want)
			}
			if sent := draftChanges(t, api); !reflect.DeepEqual(sent, []string{tt.sent}) {
				t.Errorf("sent %q, want %q", sent, tt.sent)
			}
			assertLogged(t, "o/r", map[string]any{"status": 200.0, "url": draftPRURL}, nil)
			assertNoSecret(t, got)

			text := run(t, opts{api: draftAPI(t, before, true, changedTo(after)).Server}, append([]string{"pr", "ready", "7"}, tt.args...)...)
			if text.code != output.OK || text.stdout != draftPRURL+"\n" {
				t.Errorf("text: got %d %q %q", text.code, text.stdout, text.stderr)
			}
		})
	}
}

func TestPRReadyInTheWantedStateSucceedsWithoutAWrite(t *testing.T) {
	for _, tt := range []struct {
		args  []string
		draft bool
		says  string
	}{
		{nil, false, "already ready for review"},
		{[]string{"--undo"}, true, "already a draft"},
	} {
		githubRepo(t)
		api := draftAPI(t, draftNode("OPEN", tt.draft), true, "")

		got := run(t, opts{api: api.Server}, append([]string{"pr", "ready", "7", "--json", "isDraft"}, tt.args...)...)
		dry := run(t, opts{api: api.Server}, append([]string{"pr", "ready", "7", "--dry-run"}, tt.args...)...)

		if want := fmt.Sprintf(`{"isDraft":%t}`+"\n", tt.draft); got.code != output.OK || got.stdout != want || !strings.Contains(got.stderr, tt.says) {
			t.Errorf("%v: got %d %q %q", tt.args, got.code, got.stdout, got.stderr)
		}
		if dry.code != output.OK || dry.stdout != "nothing to send\n" {
			t.Errorf("%v --dry-run: got %d %q %q", tt.args, dry.code, dry.stdout, dry.stderr)
		}
		if sent, log := draftChanges(t, api), auditLog(t); len(sent)+len(log) != 0 {
			t.Errorf("%v: sent %v and logged %v, want nothing", tt.args, sent, log)
		}
	}
}

func TestPRReadyStopsWhereTheStateCannotChange(t *testing.T) {
	tests := []struct {
		name          string
		args          []string
		pr            string
		draftsAllowed bool
		kind          string
	}{
		{"a closed draft", nil, draftNode("CLOSED", true), true, "closed"},
		{"a merged pull request", nil, draftNode("MERGED", false), true, "merged"},
		{"--undo on a plan without drafts", []string{"--undo"}, draftNode("OPEN", false), false, "drafts_unavailable"},
		{"--undo --dry-run on a plan without drafts", []string{"--undo", "--dry-run"}, draftNode("OPEN", false), false, "drafts_unavailable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			api := draftAPI(t, tt.pr, tt.draftsAllowed, "")

			got := run(t, opts{api: api.Server}, append([]string{"pr", "ready", "7", "--json"}, tt.args...)...)

			if e := jsonError(t, got.stderr); got.code != output.Unmet || e["kind"] != tt.kind || got.stdout != "" {
				t.Errorf("got %d %v %q, want %d %s", got.code, e, got.stdout, output.Unmet, tt.kind)
			}
			if sent, log := draftChanges(t, api), auditLog(t); len(sent)+len(log) != 0 {
				t.Errorf("sent %v and logged %v, want nothing", sent, log)
			}
		})
	}
}

// A repository can lose drafts with its plan while it still has some.
func TestPRReadyWorksOnAPlanWithoutDrafts(t *testing.T) {
	githubRepo(t)
	api := draftAPI(t, draftNode("OPEN", true), false, changedTo(draftNode("OPEN", false)))

	got := run(t, opts{api: api.Server}, "pr", "ready", "7")

	if sent := draftChanges(t, api); got.code != output.OK || len(sent) != 1 {
		t.Errorf("got %d %q, sent %q", got.code, got.stderr, sent)
	}
}

func TestPRReadyWhenSomeoneElseWasFirst(t *testing.T) {
	githubRepo(t)
	api := draftAPI(t, draftNode("OPEN", false), true, data(`{"changed":null}`))

	got := run(t, opts{api: api.Server}, "pr", "ready", "7", "--undo", "--json", "number,isDraft")

	if got.code != output.OK || got.stdout != `{"number":7,"isDraft":true}`+"\n" {
		t.Errorf("got %d %q %q", got.code, got.stdout, got.stderr)
	}
}

func TestPRReadyRefusalIsClassifiedAndLogged(t *testing.T) {
	for errType, want := range map[string]struct {
		code output.ExitCode
		kind string
	}{
		"FORBIDDEN":     {output.Forbidden, "missing_scope"},
		"UNPROCESSABLE": {output.Usage, "validation_failed"},
	} {
		t.Run(errType, func(t *testing.T) {
			githubRepo(t)
			api := draftAPI(t, draftNode("OPEN", true), true, gqlError(errType))

			got := run(t, opts{api: api.Server}, "pr", "ready", "7", "--json")

			if e := jsonError(t, got.stderr); got.code != want.code || e["kind"] != want.kind || got.stdout != "" {
				t.Errorf("got %d %v %q", got.code, e, got.stdout)
			}
			assertLogged(t, "o/r", map[string]any{"status": 200.0, "url": draftPRURL}, want.kind)
		})
	}
}

func TestPRReadyDryRunSendsAndLogsNothing(t *testing.T) {
	githubRepo(t)
	api := draftAPI(t, draftNode("OPEN", true), true, "")

	got := run(t, opts{api: api.Server}, "pr", "ready", "7", "--dry-run", "--json")

	plan := decode[struct {
		Operations []struct {
			Method, Path string
			Body         gqlCall
		}
	}](t, got.stdout).Operations
	if got.code != output.OK || len(plan) != 1 || plan[0].Path != "/graphql" || plan[0].Body.Variables["id"] != "PR_7" ||
		!strings.Contains(plan[0].Body.Query, "markPullRequestReadyForReview(") {
		t.Errorf("got %d %+v", got.code, plan)
	}
	if sent, log := draftChanges(t, api), auditLog(t); len(sent)+len(log) != 0 {
		t.Errorf("sent %v and logged %v, want nothing", sent, log)
	}
}
