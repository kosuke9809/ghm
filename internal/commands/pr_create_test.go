package commands_test

import (
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

// featRepo makes a repository whose only remote, origin, is github.com/o/r,
// with origin/main at its first commit and the branch feat one commit ahead,
// whose upstream is origin's feat. It returns feat's commit.
func featRepo(t *testing.T, cmds ...[]string) string {
	t.Helper()
	githubRepo(t, append([][]string{
		commitArgs("base"),
		{"update-ref", "refs/remotes/origin/main", "HEAD"},
		{"checkout", "-q", "-b", "feat"},
		commitArgs("Add the thing\n\nBecause it was missing."),
		{"config", "branch.feat.remote", "origin"},
		{"config", "branch.feat.merge", "refs/heads/feat"},
	}, cmds...)...)
	return gitOut(t, "rev-parse", "HEAD")
}

// prWorld answers what pr create asks GitHub about o/r, where the branch is
// at sha and no pull request is open for it, and accepts every write.
func prWorld(sha string) map[string]route {
	return map[string]route{
		"GET /repos/{owner}/{repo}":                                reply(200, `{"default_branch":"main"}`),
		"GET /repos/{owner}/{repo}/branches/{branch}":              reply(200, `{"commit":{"sha":"`+sha+`"}}`),
		"GET /repos/{owner}/{repo}/pulls":                          reply(200, `[]`),
		"POST /repos/{owner}/{repo}/pulls":                         reply(201, `{"number":7,"html_url":"https://github.com/o/r/pull/7"}`),
		"GET /repos/{owner}/{repo}/pulls/{n}/reviews":              reply(200, `[]`),
		"POST /repos/{owner}/{repo}/pulls/{n}/requested_reviewers": reply(201, `{}`),
		"POST /repos/{owner}/{repo}/pulls/{n}/copilot-code-review": reply(201, `{"node_id":"CR_1","state":"PENDING"}`),
		"POST /repos/{owner}/{repo}/issues/{n}/labels":             reply(200, `[]`),
		"POST /repos/{owner}/{repo}/issues/{n}/assignees":          reply(201, `{}`),
		"PATCH /repos/{owner}/{repo}/issues/{n}":                   reply(200, `{}`),
		"GET /repos/{owner}/{repo}/milestones":                     reply(200, `[{"number":3,"title":"v1"}]`),
		"GET /user":                                                reply(200, `{"login":"me"}`),
		"POST /graphql":                                            reply(200, data(`{"repository":{"pullRequest":`+prViewNode+`}}`)),
	}
}

func createdBody(title, body string) string {
	return `POST /repos/o/r/pulls {"base":"main","body":` + jsonString(body) + `,"draft":false,"head":"feat","title":` + jsonString(title) + `}`
}

func jsonString(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	return `"` + r.Replace(s) + `"`
}

func TestPRCreateOpensAPullRequest(t *testing.T) {
	sha := featRepo(t)
	api := restAPI(t, prWorld(sha))

	got := run(t, opts{api: api.Server}, "pr", "create", "--title", "Fix it", "--body", "Details", "--json")

	if got.code != output.OK {
		t.Fatalf("got %d %s", got.code, got.stderr)
	}
	if want := []string{createdBody("Fix it", "Details")}; !reflect.DeepEqual(api.Writes(), want) {
		t.Errorf("writes = %q, want %q", api.Writes(), want)
	}
	pr := decode[map[string]any](t, got.stdout)
	if pr["number"] != 7.0 || pr["url"] != "https://github.com/o/r/pull/7" || pr["existing"] != false ||
		!reflect.DeepEqual(pr["mismatches"], []any{}) || !reflect.DeepEqual(pr["warnings"], []any{}) || pr["mergeable"] == nil {
		t.Errorf("printed %v", pr)
	}
	log := auditLog(t)
	if len(log) != 1 {
		t.Fatalf("audit log has %d lines, want 1", len(log))
	}
	result, _ := log[0]["result"].(map[string]any)
	if log[0]["repo"] != "o/r" || log[0]["target"] != "#7" || result["status"] != 201.0 || result["url"] != "https://github.com/o/r/pull/7" {
		t.Errorf("audit line = %v", log[0])
	}
	if cmd, _ := log[0]["command"].([]any); !reflect.DeepEqual(cmd, []any{"pr", "create", "--title", "Fix it", "--body", "Details", "--json"}) {
		t.Errorf("audit command = %v", log[0]["command"])
	}
	assertNoSecret(t, got)
}

func TestPRCreatePrintsTheURLForAPerson(t *testing.T) {
	sha := featRepo(t)
	api := restAPI(t, prWorld(sha))

	got := run(t, opts{api: api.Server}, "pr", "create", "--title", "Fix it")

	if got.code != output.OK || got.stdout != "https://github.com/o/r/pull/7\n" {
		t.Errorf("got %d %q %q", got.code, got.stdout, got.stderr)
	}
}

func TestPRCreateDryRunSendsNoWriteAndLogsNothing(t *testing.T) {
	sha := featRepo(t)
	api := restAPI(t, prWorld(sha))

	got := run(t, opts{api: api.Server}, "pr", "create", "--title", "Fix it", "--reviewer", "alice", "--dry-run", "--json")

	if got.code != output.OK {
		t.Fatalf("got %d %s", got.code, got.stderr)
	}
	if w := api.Writes(); len(w) != 0 {
		t.Errorf("writes = %q, want none", w)
	}
	plan := decode[struct {
		Operations []struct {
			Method, Path string
			Body         map[string]any
		}
	}](t, got.stdout)
	if len(plan.Operations) != 2 || plan.Operations[0].Path != "/repos/o/r/pulls" || plan.Operations[0].Body["title"] != "Fix it" ||
		plan.Operations[1].Path != "/repos/o/r/pulls/{number}/requested_reviewers" {
		t.Errorf("plan = %+v", plan)
	}
	if log := auditLog(t); len(log) != 0 {
		t.Errorf("audit log = %v, want nothing", log)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("XDG_STATE_HOME"), "ghm")); !os.IsNotExist(err) {
		t.Errorf("audit directory exists: %v", err)
	}
}

const existingPR = `[{"number":5,"title":"Old title","body":"Details\r\n","draft":false,"html_url":"https://github.com/o/r/pull/5",` +
	`"base":{"ref":"main"},"labels":[{"name":"bug"}],"requested_reviewers":[{"login":"alice"}],"requested_teams":[],"assignees":[]}]`

func TestPRCreateReturnsTheExistingPullRequest(t *testing.T) {
	sha := featRepo(t)
	world := prWorld(sha)
	world["GET /repos/{owner}/{repo}/pulls"] = func(c restCall) (int, string) {
		if !strings.Contains(c.Query, "head=o%3Afeat") || !strings.Contains(c.Query, "state=open") {
			return 200, `[]`
		}
		return 200, existingPR
	}
	world["GET /repos/{owner}/{repo}/pulls/{n}/reviews"] = reply(200,
		`[{"user":{"login":"carol"},"state":"APPROVED"},{"user":{"login":"copilot-pull-request-reviewer[bot]"},"state":"COMMENTED"}]`)
	api := restAPI(t, world)

	got := run(t, opts{api: api.Server}, "pr", "create", "--title", "New title", "--body", "Details",
		"--reviewer", "alice,bob,carol,copilot", "--label", "bug,docs", "--json")

	if got.code != output.OK {
		t.Fatalf("got %d %s", got.code, got.stderr)
	}
	want := []string{
		`POST /repos/o/r/pulls/5/requested_reviewers {"reviewers":["bob"]}`,
		`POST /repos/o/r/issues/5/labels {"labels":["docs"]}`,
	}
	if !reflect.DeepEqual(api.Writes(), want) {
		t.Errorf("writes = %q, want %q", api.Writes(), want)
	}
	pr := decode[map[string]any](t, got.stdout)
	if pr["existing"] != true || !reflect.DeepEqual(pr["mismatches"], []any{"title"}) {
		t.Errorf("printed existing %v, mismatches %v", pr["existing"], pr["mismatches"])
	}
	if !strings.Contains(got.stderr, "already exists") || !strings.Contains(got.stderr, "warning: it differs in title") {
		t.Errorf("stderr = %q", got.stderr)
	}
	if log := auditLog(t); len(log) != 1 || log[0]["target"] != "#5" {
		t.Errorf("audit log = %v", log)
	}
}

func TestPRCreateWithNothingMissingChangesNothing(t *testing.T) {
	sha := featRepo(t)
	world := prWorld(sha)
	world["GET /repos/{owner}/{repo}/pulls"] = reply(200, existingPR)
	api := restAPI(t, world)

	got := run(t, opts{api: api.Server}, "pr", "create", "--reviewer", "alice", "--label", "bug")

	if got.code != output.OK || got.stdout != "https://github.com/o/r/pull/7\n" || strings.Contains(got.stderr, "warning") {
		t.Errorf("got %d %q %q", got.code, got.stdout, got.stderr)
	}
	if w := api.Writes(); len(w) != 0 {
		t.Errorf("writes = %q, want none", w)
	}
	if log := auditLog(t); len(log) != 0 {
		t.Errorf("audit log = %v, want nothing", log)
	}
}

func TestPRCreateRefusesAnExistingPullRequestWithAnotherBase(t *testing.T) {
	sha := featRepo(t)
	world := prWorld(sha)
	world["GET /repos/{owner}/{repo}/pulls"] = reply(200, existingPR)
	api := restAPI(t, world)

	got := run(t, opts{api: api.Server}, "pr", "create", "--base", "release", "--label", "docs", "--json")

	e := jsonError(t, got.stderr)
	if got.code != output.Unmet || e["kind"] != "base_mismatch" || e["number"] != 5.0 || e["base"] != "main" {
		t.Errorf("got %d %v", got.code, e)
	}
	if w := api.Writes(); len(w) != 0 {
		t.Errorf("writes = %q, want none", w)
	}
}

func TestPRCreateRefusesAnUnpushedBranch(t *testing.T) {
	tests := []struct {
		name     string
		git      [][]string
		branch   route
		wantHint string
	}{
		{"not on GitHub", nil, reply(404, `{"message":"Branch not found"}`), "git push -u origin feat"},
		{"behind the local branch", [][]string{commitArgs("unpushed")}, nil, "git push -u origin feat"},
		{"no upstream", [][]string{{"config", "--unset", "branch.feat.remote"}}, nil, "git push -u origin feat"},
		{"upstream under another name", [][]string{{"config", "branch.feat.merge", "refs/heads/feature"}},
			reply(404, `{"message":"Branch not found"}`), "git push -u origin feat:feature"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sha := featRepo(t)
			for _, args := range tt.git {
				gitOut(t, args...)
			}
			world := prWorld(sha)
			if tt.branch != nil {
				world["GET /repos/{owner}/{repo}/branches/{branch}"] = tt.branch
			}
			api := restAPI(t, world)

			got := run(t, opts{api: api.Server}, "pr", "create", "--title", "x", "--json")

			if e := jsonError(t, got.stderr); got.code != output.Usage || e["kind"] != "not_pushed" || !strings.Contains(e["hint"].(string), tt.wantHint) {
				t.Errorf("got %d %v, want 2 with hint %q", got.code, e, tt.wantHint)
			}
			if w := api.Writes(); len(w) != 0 {
				t.Errorf("writes = %q, want none", w)
			}
		})
	}
}

func TestPRCreateAcceptsALocalBranchBehindGitHub(t *testing.T) {
	featRepo(t, commitArgs("pushed later"))
	ahead := gitOut(t, "rev-parse", "HEAD")
	gitOut(t, "reset", "-q", "--hard", "HEAD~1")
	api := restAPI(t, prWorld(ahead))

	got := run(t, opts{api: api.Server}, "pr", "create", "--title", "x")

	if got.code != output.OK || len(api.Writes()) != 1 {
		t.Errorf("got %d %q, writes %q", got.code, got.stderr, api.Writes())
	}
}

func TestPRCreateNeedsATitle(t *testing.T) {
	t.Run("no terminal", func(t *testing.T) {
		sha := featRepo(t)
		api := restAPI(t, prWorld(sha))

		got := run(t, opts{api: api.Server}, "pr", "create", "--body", "x")

		if got.code != output.Usage || !strings.Contains(got.stderr, "--title") || len(api.Writes()) != 0 {
			t.Errorf("got %d %q, writes %q", got.code, got.stderr, api.Writes())
		}
	})
	t.Run("terminal asks", func(t *testing.T) {
		sha := featRepo(t)
		api := restAPI(t, prWorld(sha))

		got := run(t, opts{api: api.Server, interactive: true, stdin: "Typed title\n"}, "pr", "create", "--body", "x")

		if want := []string{createdBody("Typed title", "x")}; got.code != output.OK || !reflect.DeepEqual(api.Writes(), want) {
			t.Errorf("got %d %q, writes %q", got.code, got.stderr, api.Writes())
		}
	})
}

func TestPRCreateFill(t *testing.T) {
	t.Run("one commit", func(t *testing.T) {
		sha := featRepo(t)
		api := restAPI(t, prWorld(sha))

		got := run(t, opts{api: api.Server}, "pr", "create", "--fill")

		if want := []string{createdBody("Add the thing", "Because it was missing.")}; got.code != output.OK || !reflect.DeepEqual(api.Writes(), want) {
			t.Errorf("got %d %q, writes %q", got.code, got.stderr, api.Writes())
		}
	})
	t.Run("several commits", func(t *testing.T) {
		featRepo(t, commitArgs("Test the thing"))
		sha := gitOut(t, "rev-parse", "HEAD")
		gitOut(t, "branch", "-m", "add_the-thing")
		gitOut(t, "config", "branch.add_the-thing.remote", "origin")
		gitOut(t, "config", "branch.add_the-thing.merge", "refs/heads/add_the-thing")
		api := restAPI(t, prWorld(sha))

		got := run(t, opts{api: api.Server}, "pr", "create", "--fill", "--title", "Kept title")

		created, _ := api.Find(http.MethodPost, "/repos/o/r/pulls")
		body := decode[map[string]any](t, created.Body)
		if got.code != output.OK || body["title"] != "Kept title" || body["body"] != "- **Add the thing**\n- **Test the thing**\n" {
			t.Errorf("got %d %q, created %v", got.code, got.stderr, body)
		}
	})
	t.Run("several commits name the branch", func(t *testing.T) {
		featRepo(t, commitArgs("Test the thing"))
		sha := gitOut(t, "rev-parse", "HEAD")
		gitOut(t, "branch", "-m", "add_the-thing")
		gitOut(t, "config", "branch.add_the-thing.remote", "origin")
		gitOut(t, "config", "branch.add_the-thing.merge", "refs/heads/add_the-thing")
		api := restAPI(t, prWorld(sha))

		run(t, opts{api: api.Server}, "pr", "create", "--fill")

		created, _ := api.Find(http.MethodPost, "/repos/o/r/pulls")
		if body := decode[map[string]any](t, created.Body); body["title"] != "add the thing" {
			t.Errorf("created %v", body)
		}
	})
}

func TestPRCreateBodyTemplate(t *testing.T) {
	tests := []struct {
		name   string
		config string
		args   []string
		want   string
	}{
		{"default file", "", nil, "default template\n"},
		{"config", "pr:\n  template: docs/pr.md\n", nil, "config template\n"},
		{"flag over config", "pr:\n  template: docs/pr.md\n", []string{"--template", "named.md"}, "named template\n"},
		{"body over template", "pr:\n  template: docs/pr.md\n", []string{"--body", "given"}, "given"},
		{"closes after the template", "", []string{"--closes", "12", "--closes", "13"}, "default template\n\nCloses #12\nCloses #13"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sha := featRepo(t)
			writeFile(t, ".github/pull_request_template.md", "default template\n")
			writeFile(t, "docs/pr.md", "config template\n")
			writeFile(t, ".github/PULL_REQUEST_TEMPLATE/named.md", "named template\n")
			if tt.config != "" {
				writeFile(t, ".ghm.yml", tt.config)
			}
			api := restAPI(t, prWorld(sha))

			got := run(t, opts{api: api.Server}, append([]string{"pr", "create", "--title", "t"}, tt.args...)...)

			created, _ := api.Find(http.MethodPost, "/repos/o/r/pulls")
			if body := decode[map[string]any](t, created.Body); got.code != output.OK || body["body"] != tt.want {
				t.Errorf("got %d %q, body %q, want %q", got.code, got.stderr, body["body"], tt.want)
			}
		})
	}
}

func TestPRCreateAddsReviewersLabelsAssigneesAndMilestone(t *testing.T) {
	sha := featRepo(t)
	writeFile(t, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "ghm", "config.yml"), "pr:\n  reviewers: [alice]\n  labels: [triage]\n")
	api := restAPI(t, prWorld(sha))

	got := run(t, opts{api: api.Server}, "pr", "create", "--title", "t", "--reviewer", "my-org/backend,copilot",
		"--label", "bug", "--assignee", "@me", "--milestone", "v1")

	if got.code != output.OK {
		t.Fatalf("got %d %s", got.code, got.stderr)
	}
	want := []string{
		createdBody("t", ""),
		`POST /repos/o/r/pulls/7/requested_reviewers {"reviewers":["alice"],"team_reviewers":["backend"]}`,
		`POST /repos/o/r/pulls/7/copilot-code-review`,
		`POST /repos/o/r/issues/7/labels {"labels":["triage","bug"]}`,
		`POST /repos/o/r/issues/7/assignees {"assignees":["me"]}`,
		`PATCH /repos/o/r/issues/7 {"milestone":3}`,
	}
	if !reflect.DeepEqual(api.Writes(), want) {
		t.Errorf("writes =\n%q\nwant\n%q", api.Writes(), want)
	}
	copilot, _ := api.Find(http.MethodPost, "/repos/o/r/pulls/7/copilot-code-review")
	if v := copilot.Header.Get("X-GitHub-Api-Version"); v != "2026-03-10" {
		t.Errorf("Copilot request API version = %q", v)
	}
}

func TestPRCreateWarnsAboutWhatItCannotAdd(t *testing.T) {
	sha := featRepo(t)
	world := prWorld(sha)
	world["POST /repos/{owner}/{repo}/issues/{n}/labels"] = reply(422, `{"message":"Validation Failed"}`)
	world["POST /repos/{owner}/{repo}/pulls/{n}/copilot-code-review"] = reply(409, `{"message":"already pending"}`)
	api := restAPI(t, world)

	got := run(t, opts{api: api.Server}, "pr", "create", "--title", "t", "--label", "nope", "--reviewer", "copilot", "--milestone", "v9", "--json")

	if got.code != output.OK {
		t.Fatalf("got %d %s", got.code, got.stderr)
	}
	var steps []string
	for _, w := range decode[struct {
		Warnings []struct{ Step, Error string }
	}](t, got.stdout).Warnings {
		steps = append(steps, w.Step)
	}
	if !reflect.DeepEqual(steps, []string{"label", "milestone"}) {
		t.Errorf("warning steps = %v, want label and milestone", steps)
	}
	if !strings.Contains(got.stderr, "warning: could not add label") || !strings.Contains(got.stderr, "warning: could not add milestone") {
		t.Errorf("stderr = %q", got.stderr)
	}
}

func TestPRCreateUsesTheWorkRepositoryAndItsAccount(t *testing.T) {
	asked := filepath.Join(t.TempDir(), "asked")
	helper := "#!/bin/sh\ncat >>'" + asked + "'\n[ \"$1\" = get ] && printf 'password=%s\\n' '" + secret + "'\n"
	gitRepo(t, helper,
		[]string{"remote", "add", "upstream", "https://github.com/up/r.git"},
		[]string{"remote", "add", "origin", "https://alice@github.com/alice/r.git"},
		[]string{"config", "ghm.base-repo", "up/r"},
		commitArgs("base"),
		[]string{"checkout", "-q", "-b", "feat"},
		[]string{"config", "branch.feat.remote", "origin"},
		[]string{"config", "branch.feat.merge", "refs/heads/feat"},
	)
	world := prWorld(gitOut(t, "rev-parse", "HEAD"))
	world["GET /repos/{owner}/{repo}/branches/{branch}"] = func(c restCall) (int, string) {
		if c.Path != "/repos/alice/r/branches/feat" {
			return 404, `{}`
		}
		return 200, `{"commit":{"sha":"` + gitOut(t, "rev-parse", "HEAD") + `"}}`
	}
	api := restAPI(t, world)

	got := run(t, opts{api: api.Server}, "pr", "create", "--title", "t")

	if got.code != output.OK {
		t.Fatalf("got %d %s", got.code, got.stderr)
	}
	if list, _ := api.Find(http.MethodGet, "/repos/up/r/pulls"); !strings.Contains(list.Query, "head=alice%3Afeat") {
		t.Errorf("existing pull request lookup = %+v", list)
	}
	want := `POST /repos/up/r/pulls {"base":"main","body":"","draft":false,"head":"alice:feat","maintainer_can_modify":true,"title":"t"}`
	if w := api.Writes(); len(w) != 1 || w[0] != want {
		t.Errorf("writes = %q, want %q", w, want)
	}
	if data, _ := os.ReadFile(asked); !strings.Contains(string(data), "username=alice") {
		t.Errorf("git was asked for %q, want alice's credential", data)
	}
}

// pr checkout makes a branch follow a fork by URL when no remote points at it.
func TestPRCreateFindsThePullRequestOfABranchThatFollowsAURL(t *testing.T) {
	featRepo(t, []string{"config", "branch.feat.remote", "https://github.com/alice/r.git"}, []string{"config", "branch.feat.merge", "refs/heads/patch"})
	world := prWorld(gitOut(t, "rev-parse", "HEAD"))
	world["GET /repos/{owner}/{repo}/pulls"] = reply(200, existingPR)
	api := restAPI(t, world)

	got := run(t, opts{api: api.Server}, "pr", "create", "--title", "Old title", "--json", "existing")

	if pr := decode[map[string]any](t, got.stdout); got.code != output.OK || pr["existing"] != true || !strings.Contains(got.stderr, "pull/5") {
		t.Errorf("got %d %v %s", got.code, pr, got.stderr)
	}
	if list, _ := api.Find(http.MethodGet, "/repos/o/r/pulls"); !strings.Contains(list.Query, "head=alice%3Apatch") {
		t.Errorf("existing pull request lookup = %+v", list)
	}
}

func TestPRCreateHeadFlag(t *testing.T) {
	tests := []struct {
		head, branchPath, wantHead string
	}{
		{"bob:fix", "/repos/bob/r/branches/fix", "bob:fix"},
		{"fix", "/repos/o/r/branches/fix", "fix"},
	}
	for _, tt := range tests {
		t.Run(tt.head, func(t *testing.T) {
			featRepo(t)
			world := prWorld("0000000000000000000000000000000000000000")
			world["GET /repos/{owner}/{repo}/branches/{branch}"] = func(c restCall) (int, string) {
				if c.Path != tt.branchPath {
					return 404, `{}`
				}
				return 200, `{"commit":{"sha":"0000000000000000000000000000000000000000"}}`
			}
			api := restAPI(t, world)

			got := run(t, opts{api: api.Server}, "pr", "create", "--head", tt.head, "--title", "t")

			created, _ := api.Find(http.MethodPost, "/repos/o/r/pulls")
			if body := decode[map[string]any](t, created.Body); got.code != output.OK || body["head"] != tt.wantHead {
				t.Errorf("got %d %q, created %v", got.code, got.stderr, body)
			}
		})
	}
}

func TestPRCreateRejectsAnInvalidConfig(t *testing.T) {
	sha := featRepo(t)
	writeFile(t, ".ghm.yml", "pr:\n  reviewer: [alice]\n")
	api := restAPI(t, prWorld(sha))

	got := run(t, opts{api: api.Server}, "pr", "create", "--title", "t", "--json")

	if e := jsonError(t, got.stderr); got.code != output.Usage || e["kind"] != "invalid_config" || !strings.Contains(e["message"].(string), ".ghm.yml") {
		t.Errorf("got %d %v", got.code, e)
	}
	if n := len(api.Calls()); n != 0 {
		t.Errorf("got %d API calls, want none", n)
	}
}

func TestPRCreateWebOpensTheComparePage(t *testing.T) {
	sha := featRepo(t)
	api := restAPI(t, prWorld(sha))
	var opened []string

	got := run(t, opts{api: api.Server, browse: func(u string) error { opened = append(opened, u); return nil }},
		"pr", "create", "--web", "--title", "Fix it", "--label", "bug")

	want := "https://github.com/o/r/compare/main...feat?expand=1&labels=bug&title=Fix+it"
	if got.code != output.OK || !slices.Equal(opened, []string{want}) || len(api.Writes()) != 0 {
		t.Errorf("got %d %q, opened %q, writes %q", got.code, got.stderr, opened, api.Writes())
	}
}
