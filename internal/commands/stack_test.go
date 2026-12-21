package commands_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/stack"
)

// stackLab is a clone of github.com/o/r on main, at the commit base. GitHub is
// local bare repositories behind a stand-in for ssh, and api.
type stackLab struct {
	t     *testing.T
	root  string
	base  string
	api   *fakeREST
	clock *fakeClock
}

func newStackLab(t *testing.T, routes map[string]route) *stackLab {
	t.Helper()
	githubRepo(t, []string{"remote", "set-url", "origin", "git@github.com:o/r.git"}, []string{"config", "--global", "user.name", "t"},
		[]string{"config", "--global", "user.email", "t@example.com"}, []string{"config", "ghm.base-repo", "o/r"},
		[]string{"symbolic-ref", "HEAD", "refs/heads/main"})
	l := &stackLab{t: t, root: gitHubOverSSH(t), clock: &fakeClock{}}
	gitOut(t, "init", "-q", "-b", "main", l.seed())
	l.base = l.commit("main", "base")
	l.push("main")
	gitOut(t, "fetch", "-q", "origin")
	gitOut(t, "reset", "-q", "--hard", l.base)
	gitOut(t, "branch", "-q", "--set-upstream-to=origin/main")
	if routes == nil {
		routes = map[string]route{}
	}
	if _, ok := routes["POST /graphql"]; !ok {
		routes["POST /graphql"] = stackGraphQL(nil, nil)
	}
	l.api = restAPI(t, routes)
	return l
}

func (l *stackLab) seed() string { return filepath.Join(l.root, "seed") }

// commit commits file name on branch of the seed repository, which it makes
// from the seed's HEAD when it is new, and returns the commit.
func (l *stackLab) commit(branch, name string) string {
	l.t.Helper()
	if current, _ := exec.Command("git", "-C", l.seed(), "branch", "--show-current").Output(); strings.TrimSpace(string(current)) != branch {
		switchArgs := []string{"-C", l.seed(), "switch", "-q", branch}
		if err := exec.Command("git", "-C", l.seed(), "rev-parse", "--verify", "-q", "refs/heads/"+branch).Run(); err != nil {
			switchArgs = []string{"-C", l.seed(), "switch", "-q", "-c", branch}
		}
		gitOut(l.t, switchArgs...)
	}
	writeFile(l.t, filepath.Join(l.seed(), name+".txt"), name+"\n")
	gitOut(l.t, "-C", l.seed(), "add", ".")
	gitOut(l.t, "-C", l.seed(), "commit", "-q", "-m", name)
	return gitOut(l.t, "-C", l.seed(), "rev-parse", "HEAD")
}

// push puts the seed's branch on GitHub.
func (l *stackLab) push(branch string) {
	l.t.Helper()
	gitOut(l.t, "-C", l.seed(), "push", "-q", "-f", filepath.Join(l.root, "o", "r.git"), branch+":refs/heads/"+branch)
}

func (l *stackLab) run(args ...string) result {
	l.t.Helper()
	got := run(l.t, opts{api: l.api.Server, clock: l.clock}, append([]string{"stack"}, args...)...)
	assertNoSecret(l.t, got)
	return got
}

// ok runs a stack command that has to succeed, and decodes its --json.
func (l *stackLab) ok(args ...string) map[string]any {
	l.t.Helper()
	got := l.run(append(args, "--json")...)
	if got.code != output.OK {
		l.t.Fatalf("stack %v: exit %d: %s", args, got.code, got.stderr)
	}
	return decode[map[string]any](l.t, got.stdout)
}

// refused runs a stack command that has to fail with code and kind, and
// change nothing.
func (l *stackLab) refused(code output.ExitCode, kind string, args ...string) map[string]any {
	l.t.Helper()
	before := l.state()
	got := l.run(append(args, "--json")...)
	if got.code != code {
		l.t.Fatalf("stack %v: exit %d, want %d: %s", args, got.code, code, got.stderr)
	}
	e := jsonError(l.t, got.stderr)
	if e["kind"] != kind {
		l.t.Errorf("stack %v: kind %v, want %s: %s", args, e["kind"], kind, got.stderr)
	}
	if after := l.state(); after != before {
		l.t.Errorf("stack %v changed\n%s\ninto\n%s", args, before, after)
	}
	return e
}

// state is all that a stack command could change: branches, HEAD, config,
// the files, and the stacks.
func (l *stackLab) state() string {
	l.t.Helper()
	stacks, _ := os.ReadFile(l.stacksFile())
	return gitOut(l.t, "for-each-ref", "refs/heads") + "\n" + gitOut(l.t, "config", "--local", "--list") + "\n" +
		gitOut(l.t, "status", "--porcelain=v2", "--branch") + "\n" + string(stacks)
}

func (l *stackLab) stacksFile() string {
	return filepath.Join(gitOut(l.t, "rev-parse", "--path-format=absolute", "--git-common-dir"), "ghm", "stacks.json")
}

// stacks are the local stacks, as the store has them.
func (l *stackLab) stacks() []stack.Stack {
	l.t.Helper()
	f, err := stack.Open(filepath.Dir(filepath.Dir(l.stacksFile()))).Read()
	if err != nil {
		l.t.Fatal(err)
	}
	return f.Stacks
}

// writeStacks gives the clone these local stacks.
func (l *stackLab) writeStacks(stacks ...stack.Stack) {
	l.t.Helper()
	data, err := json.Marshal(stack.File{Version: 1, Stacks: stacks})
	if err != nil {
		l.t.Fatal(err)
	}
	writeFile(l.t, l.stacksFile(), string(data))
}

func rev(t *testing.T, ref string) string {
	t.Helper()
	return gitOut(t, "rev-parse", "--verify", "-q", ref)
}

// prNode is a pull request from branch of o/r as GraphQL gives it.
func stackPRNode(number int, branch, state string) string {
	return fmt.Sprintf(`{"number":%d,"url":"https://github.com/o/r/pull/%[1]d","state":%q,"isDraft":false,"isInMergeQueue":false,`+
		`"headRefName":%q,"headRepositoryOwner":{"login":"o"}}`, number, state, branch)
}

var prByNumber = regexp.MustCompile(`(\w+):pullRequest\(number:(\d+)\)`)

// stackGraphQL answers the GraphQL queries that find pull requests, from the
// pull requests of each branch, newest first, and those by number.
func stackGraphQL(byBranch map[string][]string, byNumber map[int]string) route {
	return func(c restCall) (int, string) {
		var body struct {
			Query     string
			Variables map[string]any
		}
		if err := json.Unmarshal([]byte(c.Body), &body); err != nil {
			return 400, err.Error()
		}
		repo := map[string]json.RawMessage{}
		for _, m := range prByNumber.FindAllStringSubmatch(body.Query, -1) {
			n, _ := strconv.Atoi(m[2])
			repo[m[1]] = json.RawMessage(cmpOr(byNumber[n], "null"))
		}
		for name, v := range body.Variables {
			if branch, ok := v.(string); ok && name != "owner" && name != "repo" {
				if name == "head" {
					name = "pullRequests"
				}
				repo[name] = json.RawMessage(`{"nodes":[` + strings.Join(byBranch[branch], ",") + `]}`)
			}
		}
		out, _ := json.Marshal(map[string]any{"data": map[string]any{"repository": repo}})
		return 200, string(out)
	}
}

func cmpOr(s, or string) string {
	if s == "" {
		return or
	}
	return s
}

func TestStackInitStartsAStackOnTheTrunk(t *testing.T) {
	l := newStackLab(t, nil)

	got := l.ok("init", "a", "b")

	want := map[string]any{"trunk": "main", "branches": []any{"a", "b"}, "created": []any{"a", "b"}, "branch": "b", "rerereEnabled": true}
	for k, v := range want {
		if fmt.Sprint(got[k]) != fmt.Sprint(v) {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
	if currentBranchOf(t) != "b" || rev(t, "refs/heads/a") != l.base || rev(t, "refs/heads/b") != l.base {
		t.Errorf("on %s, a at %s, b at %s; want on b, both at %s", currentBranchOf(t), rev(t, "a"), rev(t, "b"), l.base)
	}
	for _, key := range []string{"rerere.enabled", "rerere.autoupdate"} {
		if v := gitOut(t, "config", "--local", key); v != "true" {
			t.Errorf("%s = %q, want true in the repository's own config", key, v)
		}
	}
	if s := l.stacks(); len(s) != 1 || s[0].String() != "main ← a ← b" || s[0].Branches[0].Base != l.base || s[0].Branches[1].Base != l.base {
		t.Errorf("stacks %+v, want main ← a ← b based on %s", s, l.base)
	}
	if got := l.ok("init", "--base", "b", "c"); got["rerereEnabled"] != false {
		t.Errorf("turned on rerere again: %v", got)
	}
}

func TestStackInitSaysThatItTurnedOnRerere(t *testing.T) {
	l := newStackLab(t, nil)

	got := l.run("init", "a")

	if got.code != output.OK || !strings.Contains(got.stdout, "rerere") || !strings.Contains(got.stdout, "main ← a") {
		t.Errorf("got %d %q, want the stack and a word on rerere", got.code, got.stdout)
	}
}

func TestStackInitTakesBranchesThatExist(t *testing.T) {
	l := newStackLab(t, nil)
	gitOut(t, "switch", "-q", "-c", "a")
	gitOut(t, commitArgs("on a")...)
	a := rev(t, "HEAD")
	gitOut(t, "switch", "-q", "main")

	got := l.ok("init", "a", "b")

	if fmt.Sprint(got["created"]) != "[b]" || rev(t, "refs/heads/a") != a || rev(t, "refs/heads/b") != a {
		t.Errorf("created %v, a at %s, b at %s; want only b made, on a at %s", got["created"], rev(t, "a"), rev(t, "b"), a)
	}
	if s := l.stacks()[0]; s.Branches[0].Base != l.base || s.Branches[1].Base != a {
		t.Errorf("bases %s, %s; want %s, %s", s.Branches[0].Base, s.Branches[1].Base, l.base, a)
	}
}

func TestStackInitMakesTheTrunkFromTheRemote(t *testing.T) {
	l := newStackLab(t, nil)
	develop := l.commit("develop", "develop")
	l.push("develop")
	gitOut(t, "fetch", "-q", "origin")
	gitOut(t, "remote", "set-head", "origin", "develop")

	got := l.ok("init", "a")

	if got["trunk"] != "develop" || rev(t, "refs/heads/develop") != develop || rev(t, "refs/heads/a") != develop {
		t.Errorf("trunk %v, develop at %s, a at %s; want both at %s", got["trunk"], rev(t, "develop"), rev(t, "a"), develop)
	}
	if up := gitOut(t, "rev-parse", "--abbrev-ref", "develop@{upstream}"); up != "origin/develop" {
		t.Errorf("develop follows %q, want origin/develop", up)
	}
}

func TestStackInitAsksAtATerminal(t *testing.T) {
	l := newStackLab(t, nil)

	got := run(t, opts{api: l.api.Server, interactive: true, stdin: "first\n"}, "stack", "init")

	if got.code != output.OK || currentBranchOf(t) != "first" {
		t.Errorf("got %d on %s: %s", got.code, currentBranchOf(t), got.stderr)
	}
}

func TestStackInitTakesNoAnswerAsNo(t *testing.T) {
	l := newStackLab(t, nil)
	gitOut(t, "switch", "-q", "-c", "feature")

	got := run(t, opts{api: l.api.Server, interactive: true}, "stack", "init")

	if got.code != output.Usage || len(l.stacks()) != 0 {
		t.Errorf("got %d and stacks %+v: %s", got.code, l.stacks(), got.stderr)
	}
}

func TestStackInitRefuses(t *testing.T) {
	l := newStackLab(t, nil)
	l.ok("init", "a")
	gitOut(t, "switch", "-q", "main")

	l.refused(output.Unmet, "already_stacked", "init", "b", "a")
	l.refused(output.Usage, "usage", "init")
	l.refused(output.Usage, "usage", "init", "main")
	l.refused(output.Usage, "usage", "init", "x", "x")
	l.refused(output.Usage, "usage", "init", "a..b")
	l.refused(output.Usage, "no_trunk", "init", "--base", "nowhere", "x")
}

func TestStackInitDryRunIsWhatRuns(t *testing.T) {
	l := newStackLab(t, nil)
	before := l.state()

	got := l.run("init", "a", "b", "--dry-run")

	if l.state() != before {
		t.Errorf("--dry-run changed the clone")
	}
	for _, want := range []string{"git branch --no-track a main", "git branch --no-track b a", "git config --local rerere.enabled true",
		"git switch --no-overwrite-ignore --no-guess b", "write the stacks to", "main ← a ← b"} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("plan lacks %q:\n%s", want, got.stdout)
		}
	}
}

func TestStackCommandsWaitForTheLock(t *testing.T) {
	l := newStackLab(t, nil)
	store := stack.Open(filepath.Dir(filepath.Dir(l.stacksFile())))
	held, release, done := make(chan struct{}), make(chan struct{}), make(chan error)
	go func() {
		done <- store.Update(context.Background(), func(context.Context, time.Duration) error { return nil }, func(*stack.File) error {
			close(held)
			<-release
			return nil
		})
	}()
	<-held

	l.refused(output.Unmet, "locked", "init", "a")

	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if l.clock.elapsed() != stack.LockWait {
		t.Errorf("waited %s, want %s", l.clock.elapsed(), stack.LockWait)
	}
	l.ok("init", "a")
}

func TestStackAddPutsABranchOnTop(t *testing.T) {
	l := newStackLab(t, nil)
	l.ok("init", "a")
	gitOut(t, commitArgs("on a")...)
	a := rev(t, "HEAD")

	got := l.ok("add", "b")

	if got["action"] != "created" || got["branch"] != "b" || currentBranchOf(t) != "b" || rev(t, "HEAD") != a {
		t.Errorf("got %v on %s at %s, want b made at %s", got, currentBranchOf(t), rev(t, "HEAD"), a)
	}
	if s := l.stacks()[0]; s.String() != "main ← a ← b" || s.Branches[1].Base != a {
		t.Errorf("stack %v, base of b %s; want main ← a ← b on %s", s.String(), s.Branches[1].Base, a)
	}
}

func TestStackAddCommitsWithANameFromTheMessage(t *testing.T) {
	l := newStackLab(t, nil)
	l.ok("init", "a")
	gitOut(t, commitArgs("on a")...)
	writeFile(t, "new.txt", "new\n")

	got := l.ok("add", "-Am", "Add the Login endpoint!")

	if got["branch"] != "01-01-add_the_login_endpoint" || currentBranchOf(t) != got["branch"] || rev(t, "HEAD") != got["commit"] {
		t.Errorf("got %v on %s", got, currentBranchOf(t))
	}
	if subject := gitOut(t, "log", "-1", "--format=%s"); subject != "Add the Login endpoint!" || gitOut(t, "status", "--porcelain") != "" {
		t.Errorf("committed %q, status %q", subject, gitOut(t, "status", "--porcelain"))
	}
}

func TestStackAddCommitsOnATopBranchWithoutCommits(t *testing.T) {
	l := newStackLab(t, nil)
	l.ok("init", "a")
	writeFile(t, "new.txt", "new\n")
	gitOut(t, "add", "new.txt")

	got := l.ok("add", "-m", "first")

	if got["action"] != "committed" || got["branch"] != "a" || rev(t, "refs/heads/a") != got["commit"] {
		t.Errorf("got %v, want the commit on a", got)
	}
	if s := l.stacks()[0]; s.String() != "main ← a" {
		t.Errorf("stack %s, want main ← a", s.String())
	}
}

func TestStackAddTakesABranchThatExists(t *testing.T) {
	l := newStackLab(t, nil)
	l.ok("init", "a")
	gitOut(t, commitArgs("on a")...)
	gitOut(t, "branch", "b")
	gitOut(t, commitArgs("more on a")...)
	b := rev(t, "refs/heads/b")

	got := l.ok("add", "b")

	if got["action"] != "adopted" || rev(t, "refs/heads/b") != b || currentBranchOf(t) != "b" {
		t.Errorf("got %v, b at %s; want b taken as it is", got, rev(t, "b"))
	}
	if s := l.stacks()[0]; s.Branches[1].Base != b {
		t.Errorf("base of b %s, want where it forks from a, %s", s.Branches[1].Base, b)
	}
}

func TestStackAddRefuses(t *testing.T) {
	l := newStackLab(t, nil)
	l.refused(output.NotFound, "not_in_stack", "add", "x")
	l.ok("init", "a", "b")
	gitOut(t, "switch", "-q", "a")
	l.refused(output.Unmet, "not_on_top", "add", "x")
	gitOut(t, "switch", "-q", "b")
	gitOut(t, commitArgs("on b")...)
	l.refused(output.Unmet, "already_stacked", "add", "a")
	l.refused(output.Unmet, "nothing_to_commit", "add", "-m", "nothing", "x")
	l.refused(output.Usage, "usage", "add", "-A", "x")
	l.refused(output.Usage, "usage", "add", "-A", "-u", "-m", "both", "x")
	l.refused(output.Usage, "usage", "add")
}

// mergedStack gives the clone the stack main ← a ← b ← c ← d with b merged
// and its branch gone, and puts it on main.
func (l *stackLab) mergedStack() {
	l.t.Helper()
	for _, name := range []string{"a", "c", "d"} {
		gitOut(l.t, "branch", name, l.base)
	}
	l.writeStacks(stack.Stack{Trunk: "main", Branches: []stack.Branch{{Name: "a"}, {Name: "b", Merged: true}, {Name: "c"}, {Name: "d"}}})
}

func TestStackUpAndDownSkipMergedBranches(t *testing.T) {
	l := newStackLab(t, nil)
	l.mergedStack()

	for _, step := range []struct {
		args  []string
		on    string
		moved float64
	}{
		{[]string{"up"}, "a", 1},
		{[]string{"up"}, "c", 2},
		{[]string{"up", "5"}, "d", 1},
		{[]string{"up"}, "d", 0},
		{[]string{"down", "2"}, "a", -3},
		{[]string{"down"}, "a", 0},
	} {
		got := l.ok(step.args...)
		if got["branch"] != step.on || got["moved"] != step.moved || currentBranchOf(t) != step.on {
			t.Errorf("%v: got %v on %s, want %s moved %v", step.args, got, currentBranchOf(t), step.on, step.moved)
		}
	}
}

func TestStackUpSaysWhenItIsAtTheTop(t *testing.T) {
	l := newStackLab(t, nil)
	l.ok("init", "a")

	got := l.run("up")

	if got.code != output.OK || !strings.Contains(got.stdout, "already at the top") {
		t.Errorf("got %d %q", got.code, got.stdout)
	}
}

func TestStackUpToABranchOfAnotherWorktree(t *testing.T) {
	l := newStackLab(t, nil)
	l.mergedStack()
	dir := filepath.Join(t.TempDir(), "wt")
	gitOut(t, "worktree", "add", "-q", dir, "a")

	l.refused(output.Unmet, "checked_out_elsewhere", "up")
	got := l.run("up", "--print-path")

	real, _ := filepath.EvalSymlinks(dir)
	if printed, _ := filepath.EvalSymlinks(strings.TrimSpace(got.stdout)); got.code != output.OK || printed != real || currentBranchOf(t) != "main" {
		t.Errorf("got %d %q on %s, want %s", got.code, got.stdout, currentBranchOf(t), real)
	}
	got = l.run("up", "2", "--print-path")
	here, _ := filepath.EvalSymlinks(gitOut(t, "rev-parse", "--show-toplevel"))
	if printed, _ := filepath.EvalSymlinks(strings.TrimSpace(got.stdout)); printed != here || currentBranchOf(t) != "c" {
		t.Errorf("got %q on %s, want this worktree %s on c", got.stdout, currentBranchOf(t), here)
	}
}

func TestStackNavigationRefuses(t *testing.T) {
	l := newStackLab(t, nil)
	l.refused(output.NotFound, "not_in_stack", "up")
	l.mergedStack()
	l.refused(output.Usage, "usage", "up", "0")
	l.refused(output.Usage, "usage", "down", "x")
	l.writeStacks(stack.Stack{Trunk: "main", Branches: []stack.Branch{{Name: "a"}}}, stack.Stack{Trunk: "main", Branches: []stack.Branch{{Name: "c"}}})
	l.refused(output.Usage, "ambiguous_stack", "up")
}

func TestStackViewShowsThePullRequests(t *testing.T) {
	l := newStackLab(t, map[string]route{"POST /graphql": stackGraphQL(
		map[string][]string{"b": {stackPRNode(12, "b", "CLOSED"), stackPRNode(11, "b", "OPEN")}},
		map[int]string{7: stackPRNode(7, "a", "MERGED")})})
	l.ok("init", "a", "b", "c")
	l.writeStacks(stack.Stack{Number: 4, Trunk: "main", Branches: []stack.Branch{{Name: "a", PullRequest: 7}, {Name: "b"}, {Name: "c"}}})
	gitOut(t, "switch", "-q", "main")
	gitOut(t, commitArgs("on main")...)
	gitOut(t, "switch", "-q", "c")

	got := l.ok("view")

	if got["number"] != 4.0 || got["trunk"] != "main" || got["currentBranch"] != "c" {
		t.Errorf("got %v", got)
	}
	var branches []struct {
		Name                             string
		IsCurrent, IsMerged, NeedsRebase bool
		PR                               *struct {
			Number int
			State  string
		}
	}
	b, _ := json.Marshal(got["branches"])
	if err := json.Unmarshal(b, &branches); err != nil || len(branches) != 3 {
		t.Fatalf("branches %s: %v", b, err)
	}
	if a := branches[0]; !a.IsMerged || a.PR == nil || a.PR.Number != 7 || a.NeedsRebase {
		t.Errorf("a: %+v, want merged #7", a)
	}
	if b := branches[1]; b.IsMerged || b.PR == nil || b.PR.Number != 11 || !b.NeedsRebase {
		t.Errorf("b: %+v, want open #11, which needs a rebase onto main", b)
	}
	if c := branches[2]; !c.IsCurrent || c.PR != nil || c.NeedsRebase {
		t.Errorf("c: %+v, want current, without a pull request", c)
	}
}

func TestStackViewText(t *testing.T) {
	l := newStackLab(t, map[string]route{"POST /graphql": stackGraphQL(map[string][]string{"a": {stackPRNode(11, "a", "OPEN")}}, nil)})
	l.ok("init", "a", "b")

	full, short := l.run("view"), l.run("view", "--short")

	if got := l.ok("view"); got["number"] != nil {
		t.Errorf("number %v for a stack that is only local, want null", got["number"])
	}
	for _, want := range []string{"● b (current)", "○ a #11 open  https://github.com/o/r/pull/11", "base", "└ main"} {
		if !strings.Contains(full.stdout, want) {
			t.Errorf("view lacks %q:\n%s", want, full.stdout)
		}
	}
	if want := "» b (current)\n├ a ○ #11\n└ main\n"; short.stdout != want {
		t.Errorf("view --short:\n%s\nwant:\n%s", short.stdout, want)
	}
}

func TestStackViewOutsideAStack(t *testing.T) {
	l := newStackLab(t, nil)

	l.refused(output.NotFound, "not_in_stack", "view")
}

// stackEntry is a pull request of a stack on GitHub.
type stackEntry struct {
	number int
	branch string
	merged bool
}

func stackJSON(number int, base string, prs ...stackEntry) string {
	var entries []string
	for _, pr := range prs {
		state, merged := "open", "null"
		if pr.merged {
			state, merged = "closed", `"2026-01-01T00:00:00Z"`
		}
		entries = append(entries, fmt.Sprintf(`{"number":%d,"state":%q,"draft":false,"merged_at":%s,"head":{"ref":%q,"sha":"0"}}`,
			pr.number, state, merged, pr.branch))
	}
	return fmt.Sprintf(`{"number":%d,"base":{"ref":%q},"open":true,"pull_requests":[%s]}`, number, base, strings.Join(entries, ","))
}

// remoteStackLab has stack #20 on GitHub: main ← a ← b ← c, with pull
// requests #11, #12 and #13, of which #11 is merged and its branch gone.
func remoteStackLab(t *testing.T) (*stackLab, map[string]string) {
	t.Helper()
	stack20 := stackJSON(20, "main", stackEntry{11, "a", true}, stackEntry{12, "b", false}, stackEntry{13, "c", false})
	l := newStackLab(t, map[string]route{
		"GET /repos/o/r/stacks/20":  reply(200, stack20),
		"GET /repos/o/r/stacks/{n}": reply(404, `{"message":"Not Found"}`),
		"GET /repos/o/r/stacks": func(c restCall) (int, string) {
			if c.Query == "pull_request=12" || c.Query == "pull_request=13" {
				return 200, "[" + stack20 + "]"
			}
			return 200, "[]"
		},
		"POST /graphql": stackGraphQL(map[string][]string{"c": {stackPRNode(13, "c", "OPEN")}}, nil),
	})
	tips := map[string]string{}
	for _, name := range []string{"b", "c"} {
		tips[name] = l.commit(name, name)
		l.push(name)
	}
	return l, tips
}

func TestStackCheckoutByStackNumber(t *testing.T) {
	l, tips := remoteStackLab(t)

	got := l.ok("checkout", "20")

	if got["branch"] != "c" || got["number"] != 20.0 || fmt.Sprint(got["branches"]) != "[a b c]" || fmt.Sprint(got["created"]) != "[b c]" {
		t.Errorf("got %v", got)
	}
	if currentBranchOf(t) != "c" || rev(t, "refs/heads/b") != tips["b"] || rev(t, "refs/heads/c") != tips["c"] {
		t.Errorf("on %s, b at %s, c at %s; want on c, at %v", currentBranchOf(t), rev(t, "b"), rev(t, "c"), tips)
	}
	if up := gitOut(t, "rev-parse", "--abbrev-ref", "b@{upstream}"); up != "origin/b" {
		t.Errorf("b follows %q, want origin/b", up)
	}
	want := stack.Stack{Number: 20, Trunk: "main", Branches: []stack.Branch{
		{Name: "a", PullRequest: 11, Merged: true}, {Name: "b", Base: l.base, PullRequest: 12}, {Name: "c", Base: tips["b"], PullRequest: 13}}}
	if s := l.stacks(); len(s) != 1 || fmt.Sprint(s[0]) != fmt.Sprint(want) {
		t.Errorf("stacks %+v, want %+v", s, want)
	}

	again := l.ok("checkout", "20")
	if fmt.Sprint(again["created"]) != "[]" || len(l.stacks()) != 1 {
		t.Errorf("again: %v, %d stacks; want nothing new", again, len(l.stacks()))
	}
}

func TestStackCheckoutByPullRequestOrBranch(t *testing.T) {
	for name, target := range map[string]string{"number": "12", "hash": "#12", "url": "https://github.com/o/r/pull/12"} {
		t.Run(name, func(t *testing.T) {
			l, _ := remoteStackLab(t)

			if got := l.ok("checkout", target); got["branch"] != "b" || currentBranchOf(t) != "b" {
				t.Errorf("got %v on %s, want b", got, currentBranchOf(t))
			}
		})
	}
	t.Run("branch", func(t *testing.T) {
		l, _ := remoteStackLab(t)

		if got := l.ok("checkout", "c"); got["branch"] != "c" || got["number"] != 20.0 {
			t.Errorf("got %v, want c of stack #20", got)
		}
	})
}

func TestStackCheckoutOfALocalStackAsksNothing(t *testing.T) {
	l, _ := remoteStackLab(t)
	l.ok("checkout", "20")
	calls := len(l.api.Calls())

	for target, want := range map[string]string{"b": "b", "main": "b", "12": "b"} {
		if got := l.ok("checkout", target); got["branch"] != want {
			t.Errorf("checkout %s: got %v, want %s", target, got, want)
		}
	}
	if n := len(l.api.Calls()) - calls; n != 1 {
		t.Errorf("asked GitHub %d times, want only whether 12 is a stack", n)
	}
}

func TestStackCheckoutTakesInWhatGitHubHasOnTop(t *testing.T) {
	l, _ := remoteStackLab(t)
	gitOut(t, "fetch", "-q", "origin")
	gitOut(t, "branch", "--track", "b", "origin/b")
	l.writeStacks(stack.Stack{Trunk: "main", Branches: []stack.Branch{{Name: "a", Merged: true}, {Name: "b"}}})

	got := l.run("checkout", "20")

	if want := "took 1 branch of stack #20 from GitHub\nmade the branch c\n"; got.code != output.OK || !strings.HasPrefix(got.stdout, want) {
		t.Errorf("exit %d, stdout:\n%s\nwant it to start with:\n%s", got.code, got.stdout, want)
	}
	if len(l.stacks()) != 1 || l.stacks()[0].String() != "main ← a ← b ← c" || l.stacks()[0].Number != 20 {
		t.Errorf("stacks %+v", l.stacks())
	}
}

func TestStackCheckoutRefusesADivergedStack(t *testing.T) {
	l, _ := remoteStackLab(t)
	gitOut(t, "branch", "a")
	gitOut(t, "branch", "x")
	l.writeStacks(stack.Stack{Trunk: "main", Branches: []stack.Branch{{Name: "a"}, {Name: "x"}}})

	e := l.refused(output.Unmet, "stack_diverged", "checkout", "20")

	if fmt.Sprint(e["local"]) != "[a x]" || fmt.Sprint(e["remote"]) != "[a b c]" {
		t.Errorf("got %v", e)
	}
}

func TestStackCheckoutRefuses(t *testing.T) {
	l, _ := remoteStackLab(t)
	l.refused(output.NotFound, "not_found", "checkout", "99")
	l.refused(output.NotFound, "not_found", "checkout", "nowhere")
	dir := filepath.Join(t.TempDir(), "wt")
	gitOut(t, "fetch", "-q", "origin")
	gitOut(t, "worktree", "add", "-q", "-b", "c", dir, "origin/c")
	l.refused(output.Unmet, "checked_out_elsewhere", "checkout", "20")

	got := l.run("checkout", "20", "--print-path")

	real, _ := filepath.EvalSymlinks(dir)
	if printed, _ := filepath.EvalSymlinks(strings.TrimSpace(got.stdout)); got.code != output.OK || printed != real {
		t.Errorf("got %d %q, want %s", got.code, got.stdout, real)
	}
}

func TestStackCheckoutWithoutStacksOnGitHub(t *testing.T) {
	l := newStackLab(t, map[string]route{
		"GET /repos/o/r/stacks/{n}": reply(404, `{"message":"Not Found"}`),
		"GET /repos/o/r/stacks":     reply(404, `{"message":"Not Found"}`),
	})

	l.refused(output.Unmet, "stacks_unavailable", "checkout", "5")
}

func TestStackCheckoutSendsTheStacksAPIVersion(t *testing.T) {
	l, _ := remoteStackLab(t)
	l.ok("checkout", "20")

	for _, c := range l.api.Calls() {
		if strings.HasPrefix(c.Path, "/repos/o/r/stacks") && c.Header.Get("X-GitHub-Api-Version") != "2026-03-10" {
			t.Errorf("%s %s sent API version %q", c.Method, c.Path, c.Header.Get("X-GitHub-Api-Version"))
		}
	}
}

func TestStackCheckoutDryRunChangesNothing(t *testing.T) {
	l, _ := remoteStackLab(t)
	before := l.state()

	got := l.run("checkout", "20", "--dry-run")

	if l.state() != before || got.code != output.OK {
		t.Errorf("got %d, changed: %v\n%s", got.code, l.state() != before, got.stderr)
	}
	for _, want := range []string{"git fetch --quiet --no-tags origin", "+refs/heads/b:refs/remotes/origin/b", "git branch --track c refs/remotes/origin/c",
		"#20 main ← a ← b ← c"} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("plan lacks %q:\n%s", want, got.stdout)
		}
	}
	if slices.ContainsFunc(l.api.Calls(), func(c restCall) bool { return c.Method != "GET" && c.Path != "/graphql" }) {
		t.Error("--dry-run wrote to GitHub")
	}
}
