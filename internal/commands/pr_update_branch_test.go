package commands_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

const (
	behindPRURL = "https://github.com/o/r/pull/7"
	accepted    = `{"message":"Updating pull request branch.","url":"https://api.github.com/repos/o/r/pulls/7"}`
	mergeSent   = `PUT /repos/o/r/pulls/7/update-branch {"expected_head_sha":"abc123"}`
)

// behindPR is pull request 7, one commit behind main, with the fields of with
// changed. Its branch is in o/r.
func behindPR(with map[string]any) string {
	pr := map[string]any{"id": "PR_7", "number": 7, "url": behindPRURL, "state": "OPEN", "mergeable": "MERGEABLE",
		"headRefName": "feat", "headRefOid": "abc123", "headRef": map[string]any{"target": map[string]any{"oid": "abc123"}}, "baseRefName": "main", "isCrossRepository": false, "maintainerCanModify": false,
		"headRepository": map[string]any{"viewerPermission": "WRITE"}, "baseRef": compared(1)}
	maps.Copy(pr, with)
	b, _ := json.Marshal(pr)
	return string(b)
}

func compared(behindBy any) map[string]any {
	return map[string]any{"compare": map[string]any{"behindBy": behindBy}}
}

// updateAPI has pull request 7, which is pr, and answers a merge with status
// and body and a rebase with rebased.
func updateAPI(t *testing.T, pr string, status int, body, rebased string) *fakeREST {
	return restAPI(t, map[string]route{
		"PUT /repos/{owner}/{repo}/pulls/{n}/update-branch": reply(status, body),
		"POST /graphql": func(c restCall) (int, string) {
			if isMutation(c) {
				return 200, rebased
			}
			if head := decode[gqlCall](t, c.Body).Variables["head"]; head != "refs/pull/7/head" {
				t.Errorf("compared with %v", head)
			}
			return 200, data(`{"repository":{"pullRequest":` + pr + `}}`)
		},
	})
}

func updatesEverything(t *testing.T, pr string) *fakeREST {
	return updateAPI(t, pr, 202, accepted, data(`{"updatePullRequestBranch":{"clientMutationId":null}}`))
}

// rebases are the rebases sent, as "ID HEAD".
func rebases(t *testing.T, f *fakeREST) []string {
	t.Helper()
	var sent []string
	for _, c := range f.Calls() {
		if isMutation(c) {
			call := decode[gqlCall](t, c.Body)
			if !strings.Contains(call.Query, "updatePullRequestBranch(") || !strings.Contains(call.Query, "updateMethod:REBASE") {
				t.Errorf("unexpected mutation %s", call.Query)
			}
			sent = append(sent, fmt.Sprintf("%v %v", call.Variables["id"], call.Variables["head"]))
		}
	}
	return sent
}

func assertNothingSent(t *testing.T, f *fakeREST) {
	t.Helper()
	if writes, sent, log := f.Writes(), rebases(t, f), auditLog(t); len(writes)+len(sent)+len(log) != 0 {
		t.Errorf("sent %v %v and logged %v, want nothing", writes, sent, log)
	}
}

func TestPRUpdateBranchUpdatesTheHeadItRead(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		writes  []string
		rebases []string
		status  float64
		says    string
	}{
		{"merge", nil, []string{mergeSent}, nil, 202, "merging main into the branch in the background"},
		{"rebase", []string{"--rebase"}, nil, []string{"PR_7 abc123"}, 200, "rebasing the branch onto main in the background"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			api := updatesEverything(t, behindPR(nil))

			got := run(t, opts{api: api.Server}, append([]string{"pr", "update-branch", "7"}, tt.args...)...)

			if got.code != output.OK || got.stdout != behindPRURL+"\n" || !strings.Contains(got.stderr, tt.says) ||
				!strings.Contains(got.stderr, "`ghm wait ci "+behindPRURL+" --timeout 9m`") {
				t.Errorf("got %d %q %q", got.code, got.stdout, got.stderr)
			}
			if !reflect.DeepEqual(api.Writes(), tt.writes) || !reflect.DeepEqual(rebases(t, api), tt.rebases) {
				t.Errorf("sent %q %q, want %q %q", api.Writes(), rebases(t, api), tt.writes, tt.rebases)
			}
			assertLogged(t, "o/r", map[string]any{"status": tt.status, "url": behindPRURL}, nil)
			assertNoSecret(t, got)
		})
	}
}

func TestPRUpdateBranchJSON(t *testing.T) {
	githubRepo(t)

	got := run(t, opts{api: updatesEverything(t, behindPR(nil)).Server}, "pr", "update-branch", behindPRURL, "--json")

	want := map[string]any{"number": 7.0, "url": behindPRURL, "status": "updating", "baseRefName": "main", "headRefName": "feat", "headRefOid": "abc123"}
	if u := decode[map[string]any](t, got.stdout); got.code != output.OK || !reflect.DeepEqual(u, want) {
		t.Errorf("got %d %v, want %v", got.code, u, want)
	}
}

func TestPRUpdateBranchUpToDateSucceedsWithoutAWrite(t *testing.T) {
	githubRepo(t)
	api := updatesEverything(t, behindPR(map[string]any{"baseRef": compared(0)}))

	for _, args := range [][]string{nil, {"--rebase"}} {
		got := run(t, opts{api: api.Server}, append([]string{"pr", "update-branch", "7", "--json", "status"}, args...)...)
		dry := run(t, opts{api: api.Server}, append([]string{"pr", "update-branch", "7", "--dry-run"}, args...)...)

		if got.code != output.OK || got.stdout != `{"status":"up_to_date"}`+"\n" || !strings.Contains(got.stderr, "already up to date with main") {
			t.Errorf("%v: got %d %q %q", args, got.code, got.stdout, got.stderr)
		}
		if dry.code != output.OK || dry.stdout != "nothing to send\n" {
			t.Errorf("%v --dry-run: got %d %q", args, dry.code, dry.stdout)
		}
	}
	assertNothingSent(t, api)
}

// The branch has commit def456, and the pull request still shows the one
// before it.
func TestPRUpdateBranchJustAfterAPushGoesByTheBranch(t *testing.T) {
	stale := map[string]any{"headRef": map[string]any{"target": map[string]any{"oid": "def456"}}}
	with := func(more map[string]any) string {
		maps.Copy(more, stale)
		return behindPR(more)
	}
	sent := []string{`PUT /repos/o/r/pulls/7/update-branch {"expected_head_sha":"def456"}`}

	for name, pr := range map[string]string{
		"the old commit conflicted":     with(map[string]any{"mergeable": "CONFLICTING"}),
		"the old commit was up to date": with(map[string]any{"baseRef": compared(0)}),
	} {
		githubRepo(t)
		api := updatesEverything(t, pr)
		if got := run(t, opts{api: api.Server}, "pr", "update-branch", "7"); got.code != output.OK || !reflect.DeepEqual(api.Writes(), sent) {
			t.Errorf("%s: got %d %q, sent %q", name, got.code, got.stderr, api.Writes())
		}
	}

	// This is what a second run right after the first one meets.
	for _, args := range [][]string{nil, {"--rebase"}} {
		githubRepo(t)
		const nothingNew = "There are no new commits on the base branch."
		api := updateAPI(t, with(map[string]any{}), 422, `{"message":"`+nothingNew+`"}`,
			`{"data":null,"errors":[{"type":"UNPROCESSABLE","message":"`+nothingNew+`"}]}`)
		got := run(t, opts{api: api.Server}, append([]string{"pr", "update-branch", "7", "--json", "status,headRefOid"}, args...)...)
		if got.code != output.OK || got.stdout != `{"status":"up_to_date","headRefOid":"def456"}`+"\n" || !strings.Contains(got.stderr, "already up to date") {
			t.Errorf("again %v: got %d %q %q", args, got.code, got.stdout, got.stderr)
		}
	}
}

func TestPRUpdateBranchStopsBeforeAWriteThatCannotWork(t *testing.T) {
	fork := map[string]any{"viewerPermission": "READ"}
	tests := []struct {
		name string
		pr   map[string]any
		code output.ExitCode
		kind string
	}{
		{"conflict", map[string]any{"mergeable": "CONFLICTING"}, output.Conflict, "conflict"},
		{"closed", map[string]any{"state": "CLOSED"}, output.Unmet, "closed"},
		{"merged and up to date", map[string]any{"state": "MERGED", "baseRef": compared(0)}, output.Unmet, "merged"},
		{"a fork closed to maintainers", map[string]any{"isCrossRepository": true, "headRepository": fork}, output.Forbidden, "fork_not_writable"},
		{"a deleted fork", map[string]any{"isCrossRepository": true, "headRepository": nil, "headRef": nil}, output.Forbidden, "fork_not_writable"},
	}
	for _, tt := range tests {
		for _, args := range [][]string{nil, {"--rebase"}, {"--dry-run"}} {
			t.Run(tt.name+strings.Join(args, ""), func(t *testing.T) {
				githubRepo(t)
				api := updatesEverything(t, behindPR(tt.pr))

				got := run(t, opts{api: api.Server}, append([]string{"pr", "update-branch", "7", "--json"}, args...)...)

				if e := jsonError(t, got.stderr); got.code != tt.code || e["kind"] != tt.kind || got.stdout != "" {
					t.Errorf("got %d %v %q, want %d %s", got.code, e, got.stdout, tt.code, tt.kind)
				}
				assertNothingSent(t, api)
			})
		}
	}
}

func TestPRUpdateBranchLeavesTheRestToGitHub(t *testing.T) {
	fork := func(permission string) map[string]any {
		return map[string]any{"viewerPermission": permission}
	}
	for name, pr := range map[string]map[string]any{
		"a fork open to maintainers":   {"isCrossRepository": true, "maintainerCanModify": true, "headRepository": fork("READ")},
		"the viewer's own fork":        {"isCrossRepository": true, "headRepository": fork("ADMIN")},
		"the branch cannot be read":    {"headRef": nil},
		"mergeable is not known yet":   {"mergeable": "UNKNOWN"},
		"the comparison has no answer": {"baseRef": map[string]any{"compare": nil}},
	} {
		t.Run(name, func(t *testing.T) {
			githubRepo(t)
			api := updatesEverything(t, behindPR(pr))

			got := run(t, opts{api: api.Server}, "pr", "update-branch", "7")

			if want := []string{mergeSent}; got.code != output.OK || !reflect.DeepEqual(api.Writes(), want) {
				t.Errorf("got %d %q, sent %q", got.code, got.stderr, api.Writes())
			}
		})
	}
}

// The texts are the ones GitHub sent for such a pull request.
func TestPRUpdateBranchRefusalIsClassifiedAndLogged(t *testing.T) {
	message := func(text string) string { return `{"message":` + jsonString(text) + `}` }
	unprocessable := func(text string) string {
		return `{"data":{"updatePullRequestBranch":null},"errors":[{"type":"UNPROCESSABLE","message":` + jsonString(text) + `}]}`
	}
	tests := []struct {
		name   string
		rebase bool
		status int
		body   string
		code   output.ExitCode
		kind   string
	}{
		{"merge conflict", false, 422, message("merge conflict between base and head"), output.Conflict, "conflict"},
		{"merge after a push", false, 422, message("expected head sha didn’t match current head ref."), output.Unmet, "head_moved"},
		{"merge refused for another reason", false, 422, message("Something else"), output.Usage, "validation_failed"},
		{"merge forbidden", false, 403, message("Forbidden"), output.Forbidden, "missing_scope"},
		{"rebase conflict", true, 200, unprocessable("PullRequest::RebaseConflictError"), output.Conflict, "conflict"},
		{"rebase after a push", true, 200, unprocessable("head sha didn't match the current head ref."), output.Unmet, "head_moved"},
		{"rebase of a changed base", true, 200, unprocessable("base changed"), output.Unmet, "base_moved"},
		{"rebase forbidden", true, 200, gqlError("FORBIDDEN"), output.Forbidden, "missing_scope"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			args := []string{"pr", "update-branch", "7", "--json"}
			if tt.rebase {
				args = append(args, "--rebase")
			}

			got := run(t, opts{api: updateAPI(t, behindPR(nil), tt.status, tt.body, tt.body).Server}, args...)

			if e := jsonError(t, got.stderr); got.code != tt.code || e["kind"] != tt.kind || got.stdout != "" {
				t.Errorf("got %d %v %q, want %d %s", got.code, e, got.stdout, tt.code, tt.kind)
			}
			assertLogged(t, "o/r", map[string]any{"status": float64(tt.status), "url": behindPRURL}, tt.kind)
		})
	}
}

func TestPRUpdateBranchSuggestsAMergeWhenOnlyTheRebaseConflicts(t *testing.T) {
	githubRepo(t)
	for mergeable, suggests := range map[string]bool{"MERGEABLE": true, "UNKNOWN": false} {
		api := updateAPI(t, behindPR(map[string]any{"mergeable": mergeable}), 202, accepted,
			`{"data":null,"errors":[{"type":"UNPROCESSABLE","message":"PullRequest::RebaseConflictError"}]}`)

		got := run(t, opts{api: api.Server}, "pr", "update-branch", "7", "--rebase")

		if got.code != output.Conflict || strings.Contains(got.stderr, "without --rebase") != suggests {
			t.Errorf("%s: got %d %q", mergeable, got.code, got.stderr)
		}
	}
}

func TestPRUpdateBranchDryRunSendsAndLogsNothing(t *testing.T) {
	githubRepo(t)
	api := updatesEverything(t, behindPR(nil))

	merge := run(t, opts{api: api.Server}, "pr", "update-branch", "7", "--dry-run", "--json")
	rebase := run(t, opts{api: api.Server}, "pr", "update-branch", "7", "--rebase", "--dry-run", "--json")

	if want := `{"operations":[{"method":"PUT","path":"/repos/o/r/pulls/7/update-branch","body":{"expected_head_sha":"abc123"}}]}` + "\n"; merge.code != output.OK || merge.stdout != want || merge.stderr != "" {
		t.Errorf("merge: got %d %q %q, want %q", merge.code, merge.stdout, merge.stderr, want)
	}
	plan := decode[struct{ Operations []struct{ Body gqlCall } }](t, rebase.stdout).Operations
	if rebase.code != output.OK || len(plan) != 1 || !strings.Contains(plan[0].Body.Query, "updateMethod:REBASE") ||
		!reflect.DeepEqual(plan[0].Body.Variables, map[string]any{"id": "PR_7", "head": "abc123"}) {
		t.Errorf("rebase: got %d %+v", rebase.code, plan)
	}
	assertNothingSent(t, api)
}
