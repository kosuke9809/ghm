package commands_test

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/stack"
)

// commitHere commits the file name.txt on the current branch of the clone,
// and returns the commit.
func (l *stackLab) commitHere(name string) string {
	l.t.Helper()
	writeFile(l.t, name+".txt", name+"\n")
	gitOut(l.t, "add", name+".txt")
	gitOut(l.t, "commit", "-q", "-m", name)
	return rev(l.t, "HEAD")
}

// remoteTip is the commit of branch on GitHub, or "".
func (l *stackLab) remoteTip(branch string) string {
	out, _ := exec.Command("git", "-C", filepath.Join(l.root, "o", "r.git"), "rev-parse", "--verify", "-q", "refs/heads/"+branch).Output()
	return strings.TrimSpace(string(out))
}

// openPRNode is open pull request number from branch into base, as GraphQL
// gives it.
func openPRNode(number int, branch, base string, draft bool) string {
	return fmt.Sprintf(`{"id":"PR_%d","number":%[1]d,"url":"https://github.com/o/r/pull/%[1]d","state":"OPEN","isDraft":%t,`+
		`"isInMergeQueue":false,"baseRefName":%q,"headRefName":%q}`, number, draft, base, branch)
}

// prNumbers are the numbers that GitHub gives the new pull requests, by
// branch.
var prNumbers = map[string]int{"a": 11, "b": 12, "c": 13}

func makePR(c restCall) (int, string) {
	var body struct{ Head string }
	_ = json.Unmarshal([]byte(c.Body), &body)
	return 201, fmt.Sprintf(`{"number":%d,"html_url":"https://github.com/o/r/pull/%[1]d"}`, prNumbers[body.Head])
}

// submitRoutes are routes on top of those of a GitHub that has stacks of pull
// requests, makes them, and makes the stack #20 of 11 and 12.
func submitRoutes(routes map[string]route) map[string]route {
	all := map[string]route{
		"GET /repos/o/r/stacks":  reply(200, "[]"),
		"POST /repos/o/r/pulls":  makePR,
		"POST /repos/o/r/stacks": reply(201, stackJSON(20, "main", stackEntry{11, "a", false}, stackEntry{12, "b", false})),
	}
	for pattern, r := range routes {
		all[pattern] = r
	}
	return all
}

// submitLab is a clone on b of the local stack main ← a ← b, with a commit on
// each branch, and GitHub with submitRoutes.
func submitLab(t *testing.T, routes map[string]route) (*stackLab, map[string]string) {
	t.Helper()
	l := newStackLab(t, submitRoutes(routes))
	tips := map[string]string{}
	l.ok("init", "a")
	tips["a"] = l.commitHere("a")
	l.ok("add", "b")
	tips["b"] = l.commitHere("b")
	return l, tips
}

func TestStackPushPushesEveryBranchAtOnce(t *testing.T) {
	l, tips := submitLab(t, nil)

	got := l.ok("push")

	if got["remote"] != "origin" || fmt.Sprint(got["pushed"]) != "[a b]" || fmt.Sprint(got["skipped"]) != "[]" {
		t.Errorf("got %v", got)
	}
	if l.remoteTip("a") != tips["a"] || l.remoteTip("b") != tips["b"] {
		t.Errorf("GitHub has a at %q and b at %q, want %v", l.remoteTip("a"), l.remoteTip("b"), tips)
	}
	if writes := l.api.Writes(); len(writes) != 0 {
		t.Errorf("push wrote to the API: %v", writes)
	}

	gitOut(t, "commit", "-q", "--amend", "-m", "b again")
	if again := l.ok("push"); fmt.Sprint(again["pushed"]) != "[a b]" || l.remoteTip("b") != rev(t, "HEAD") {
		t.Errorf("after an amend: %v, GitHub has b at %s", again, l.remoteTip("b"))
	}
}

func TestStackPushNeverDropsCommitsItHasNotSeen(t *testing.T) {
	l, _ := submitLab(t, nil)
	theirs := l.commit("b", "theirs")
	l.push("b")

	l.refused(output.Unmet, "push_failed", "push")

	if l.remoteTip("a") != "" || l.remoteTip("b") != theirs {
		t.Errorf("GitHub has a at %q and b at %q; want no a, as the push is atomic, and b as they pushed it", l.remoteTip("a"), l.remoteTip("b"))
	}

	got := l.run("push", "--no-atomic")

	if got.code != output.Unmet || l.remoteTip("a") == "" || l.remoteTip("b") != theirs {
		t.Errorf("--no-atomic: exit %d, a at %q, b at %q; want a pushed and b not", got.code, l.remoteTip("a"), l.remoteTip("b"))
	}
}

func TestStackPushSkipsMergedAndQueuedBranches(t *testing.T) {
	l, _ := submitLab(t, map[string]route{"POST /graphql": stackGraphQL(map[string][]string{
		"a": {stackPRNode(11, "a", "MERGED")},
		"b": {strings.Replace(openPRNode(12, "b", "a", false), `"isInMergeQueue":false`, `"isInMergeQueue":true`, 1)},
	}, nil)})

	got := l.run("push")

	if got.code != output.OK || got.stdout != "nothing to push: every branch is merged or queued\nskipped a, b, merged or queued\n" {
		t.Errorf("exit %d, stdout %q", got.code, got.stdout)
	}
	if l.remoteTip("a") != "" || l.remoteTip("b") != "" {
		t.Error("pushed a merged or queued branch")
	}
	want := []stack.Branch{{Name: "a", Base: l.base, PullRequest: 11, Merged: true}, {Name: "b", Base: rev(t, "a"), PullRequest: 12}}
	if s := l.stacks(); fmt.Sprint(s[0].Branches) != fmt.Sprint(want) {
		t.Errorf("branches %+v, want %+v", s[0].Branches, want)
	}
}

func TestStackPushDryRunPushesNothing(t *testing.T) {
	l, tips := submitLab(t, nil)
	gitOut(t, "push", "-q", "origin", "a")
	gitOut(t, "fetch", "-q", "origin")

	got := l.run("push", "--dry-run")

	want := "git push --quiet --push-option=pull.stacked --atomic --force-with-lease=refs/heads/a:" + tips["a"] +
		" --force-with-lease=refs/heads/b: origin refs/heads/a:refs/heads/a refs/heads/b:refs/heads/b\n"
	if got.code != output.OK || !strings.Contains(got.stdout, want) || l.remoteTip("b") != "" {
		t.Errorf("exit %d, b on GitHub at %q, plan:\n%s\nwant:\n%s", got.code, l.remoteTip("b"), got.stdout, want)
	}
}

func TestStackSubmitMakesThePullRequestsAndTheStack(t *testing.T) {
	l, tips := submitLab(t, nil)
	writeFile(t, ".github/pull_request_template.md", "## Why\n")

	got := l.ok("submit")

	if got["number"] != 20.0 || got["url"] != "https://github.com/o/r/stack/20" || fmt.Sprint(got["pushed"]) != "[a b]" {
		t.Errorf("got %v", got)
	}
	prs, _ := json.Marshal(got["pull_requests"])
	if want := `[{"branch":"a","created":true,"number":11,"url":"https://github.com/o/r/pull/11"},` +
		`{"branch":"b","created":true,"number":12,"url":"https://github.com/o/r/pull/12"}]`; string(prs) != want {
		t.Errorf("pull_requests %s, want %s", prs, want)
	}
	want := []string{
		`POST /repos/o/r/pulls {"base":"main","body":"## Why\n","draft":true,"head":"a","title":"a"}`,
		`POST /repos/o/r/pulls {"base":"a","body":"## Why\n","draft":true,"head":"b","title":"b"}`,
		`POST /repos/o/r/stacks {"pull_requests":[11,12]}`,
	}
	if writes := l.api.Writes(); !slices.Equal(writes, want) {
		t.Errorf("writes\n%s\nwant\n%s", strings.Join(writes, "\n"), strings.Join(want, "\n"))
	}
	if c, _ := l.api.Find("POST", "/repos/o/r/stacks"); c.Header.Get("X-GitHub-Api-Version") != "2026-03-10" {
		t.Errorf("the stack went with API version %q", c.Header.Get("X-GitHub-Api-Version"))
	}
	wantStack := stack.Stack{Number: 20, Trunk: "main", Branches: []stack.Branch{
		{Name: "a", Base: l.base, PullRequest: 11}, {Name: "b", Base: tips["a"], PullRequest: 12}}}
	if s := l.stacks(); len(s) != 1 || fmt.Sprint(s[0]) != fmt.Sprint(wantStack) {
		t.Errorf("stacks %+v, want %+v", s, wantStack)
	}
	if l.remoteTip("a") != tips["a"] || l.remoteTip("b") != tips["b"] {
		t.Error("the branches are not on GitHub")
	}
}

// submittedLab is submitLab after a submit: GitHub has pull requests 11 and 12
// in stack #20, and any routes on top.
func submittedLab(t *testing.T, routes map[string]route) *stackLab {
	t.Helper()
	all := map[string]route{
		"POST /graphql":            stackGraphQL(nil, map[int]string{11: openPRNode(11, "a", "main", true), 12: openPRNode(12, "b", "a", true)}),
		"GET /repos/o/r/stacks/20": reply(200, stackJSON(20, "main", stackEntry{11, "a", false}, stackEntry{12, "b", false})),
	}
	for pattern, r := range routes {
		all[pattern] = r
	}
	l, _ := submitLab(t, nil)
	l.ok("submit")
	l.api = restAPI(t, submitRoutes(all))
	return l
}

func TestStackSubmitAgainChangesNothing(t *testing.T) {
	l := submittedLab(t, nil)

	got := l.run("submit")

	if got.code != output.OK || len(l.api.Writes()) != 0 || !strings.HasSuffix(got.stdout, "stack #20 is up to date  https://github.com/o/r/stack/20\n") {
		t.Errorf("exit %d, writes %v, stdout:\n%s", got.code, l.api.Writes(), got.stdout)
	}
}

func TestStackSubmitPutsANewBranchOnTopOfTheStack(t *testing.T) {
	conflicts := 1
	l := submittedLab(t, map[string]route{"POST /repos/o/r/stacks/20/add": func(restCall) (int, string) {
		if conflicts > 0 {
			conflicts--
			return 409, `{"message":"Stack is being modified"}`
		}
		return 200, stackJSON(20, "main", stackEntry{11, "a", false}, stackEntry{12, "b", false}, stackEntry{13, "c", false})
	}})
	l.ok("add", "c")
	l.commitHere("c")

	got := l.run("submit", "--open")

	want := []string{
		`POST /repos/o/r/pulls {"base":"b","body":"","draft":false,"head":"c","title":"c"}`,
		`POST /repos/o/r/stacks/20/add {"pull_requests":[13]}`,
		`POST /repos/o/r/stacks/20/add {"pull_requests":[13]}`,
	}
	if writes := l.api.Writes(); got.code != output.OK || !slices.Equal(writes, want) {
		t.Errorf("exit %d %s, writes\n%s\nwant\n%s", got.code, got.stderr, strings.Join(writes, "\n"), strings.Join(want, "\n"))
	}
	if l.clock.elapsed() != time.Second {
		t.Errorf("waited %s after the conflict, want 1s", l.clock.elapsed())
	}
	var ready []string
	for _, c := range l.api.Calls() {
		if strings.Contains(c.Body, "markPullRequestReadyForReview") {
			ready = append(ready, strings.TrimSpace(c.Body[strings.Index(c.Body, `"variables"`):]))
		}
	}
	if fmt.Sprint(ready) != `["variables":{"id":"PR_11"}} "variables":{"id":"PR_12"}}]` {
		t.Errorf("marked ready %v, want the drafts 11 and 12", ready)
	}
	if s := l.stacks(); s[0].Branches[2].PullRequest != 13 {
		t.Errorf("stacks %+v", s)
	}
}

func TestStackSubmitRefusesAStackThatGitHubHasOtherwise(t *testing.T) {
	l := submittedLab(t, map[string]route{
		"GET /repos/o/r/stacks/20": reply(200, stackJSON(20, "main", stackEntry{11, "a", false}, stackEntry{99, "x", false})),
	})

	got := l.run("submit", "--json")

	if e := jsonError(t, got.stderr); got.code != output.Unmet || e["kind"] != "stack_diverged" || fmt.Sprint(e["remote"]) != "[11 99]" {
		t.Errorf("exit %d, %v", got.code, e)
	}
	if len(l.api.Writes()) != 0 {
		t.Errorf("wrote %v", l.api.Writes())
	}
}

func TestStackSubmitTakesTheStackThatHasItsPullRequests(t *testing.T) {
	l, _ := submitLab(t, map[string]route{
		"POST /graphql": stackGraphQL(map[string][]string{
			"a": {openPRNode(11, "a", "main", true)}, "b": {openPRNode(12, "b", "a", true)},
		}, nil),
		"POST /repos/o/r/stacks": reply(422, `{"message":"Pull requests #11, #12 are already stacked"}`),
		"GET /repos/o/r/stacks": func(c restCall) (int, string) {
			if c.Query == "pull_request=11" {
				return 200, "[" + stackJSON(30, "main", stackEntry{11, "a", false}, stackEntry{12, "b", false}) + "]"
			}
			return 200, "[]"
		},
	})

	if got := l.ok("submit"); got["number"] != 30.0 || l.stacks()[0].Number != 30 {
		t.Errorf("got %v, stacks %+v", got, l.stacks())
	}
	if log := auditLog(t); len(log) != 1 || log[0]["result"].(map[string]any)["status"] != nil {
		t.Errorf("audit log %v, want no status: the refused stack wrote nothing", log)
	}
}

func TestStackSubmitFixesTheBaseOfAPullRequest(t *testing.T) {
	l, _ := submitLab(t, map[string]route{"POST /graphql": stackGraphQL(map[string][]string{
		"b": {openPRNode(7, "b", "main", false)},
	}, nil), "PATCH /repos/o/r/pulls/7": reply(200, "{}")})

	l.ok("submit")

	want := []string{
		`POST /repos/o/r/pulls {"base":"main","body":"","draft":true,"head":"a","title":"a"}`,
		`PATCH /repos/o/r/pulls/7 {"base":"a"}`,
		`POST /repos/o/r/stacks {"pull_requests":[11,7]}`,
	}
	if writes := l.api.Writes(); !slices.Equal(writes, want) {
		t.Errorf("writes\n%s\nwant\n%s", strings.Join(writes, "\n"), strings.Join(want, "\n"))
	}
}

func TestStackSubmitRefusesBeforeItPushes(t *testing.T) {
	t.Run("no stacks", func(t *testing.T) {
		l, _ := submitLab(t, map[string]route{"GET /repos/o/r/stacks": reply(404, `{"message":"Not Found"}`)})
		l.refused(output.Unmet, "stacks_unavailable", "submit")
	})
	t.Run("a branch without commits", func(t *testing.T) {
		l, _ := submitLab(t, nil)
		l.ok("add", "c")
		e := l.refused(output.Unmet, "no_commits", "submit")
		if !strings.Contains(fmt.Sprint(e["message"]), "branch c has no commits on top of b") {
			t.Errorf("got %v", e)
		}
	})
	t.Run("a remote of another repository", func(t *testing.T) {
		l, _ := submitLab(t, nil)
		gitOut(t, "remote", "add", "fork", "git@github.com:alice/r.git")
		l.refused(output.Usage, "usage", "submit", "--remote", "fork")
	})
}

func TestStackSubmitDryRunChangesNothing(t *testing.T) {
	l, _ := submitLab(t, nil)
	before := l.state()

	got := l.run("submit", "--dry-run")

	if got.code != output.OK || l.state() != before || len(l.api.Writes()) != 0 || l.remoteTip("a") != "" {
		t.Fatalf("exit %d %s, changed %v, writes %v", got.code, got.stderr, l.state() != before, l.api.Writes())
	}
	for _, want := range []string{"git push --quiet --push-option=pull.stacked --atomic", "POST /repos/o/r/pulls",
		`"head": "b"`, "POST /repos/o/r/stacks", `"<new pull request of a>"`, "write the stacks to"} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("plan lacks %q:\n%s", want, got.stdout)
		}
	}
}
