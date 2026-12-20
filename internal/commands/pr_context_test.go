package commands_test

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

// contextWorld is what GitHub knows about pull request 7 of o/r. The zero
// value of each field stands for a small, clean pull request.
type contextWorld struct {
	body, state string
	// merge is the mergeable_state of each request in turn, and then the last.
	merge []string
	// restHead is the head that REST shows on each request, as merge does.
	restHead []string
	// head is the commit of the checks, and base the tip of main.
	head, base   string
	files        []string
	changedFiles int
	checks       []string
	threads      []string
	jobs         map[int]fakeJob
}

const contextHead = "4444444444444444444444444444444444444444"

func changedFileJSON(name, status, patch string) string {
	b, _ := json.Marshal(map[string]any{"filename": name, "status": status, "additions": 2, "deletions": 1, "patch": patch})
	return string(b)
}

func contextAPI(t *testing.T, world contextWorld) opts {
	t.Helper()
	head := cmp.Or(world.head, contextHead)
	o := logsAPI(t, world.jobs, world.checks...)
	logs := o.api.Config.Handler
	inTurn := func(values []string, n int, otherwise string) string {
		if len(values) == 0 {
			return otherwise
		}
		return values[min(n, len(values)-1)]
	}
	mux := http.NewServeMux()
	mux.Handle("/", logs)
	asked := 0
	mux.HandleFunc("GET /repos/o/r/pulls/7", func(w http.ResponseWriter, _ *http.Request) {
		pr := map[string]any{"number": 7, "title": "Fix the thing", "state": cmp.Or(world.state, "open"),
			"html_url": "https://github.com/o/r/pull/7", "body": world.body, "mergeable_state": inTurn(world.merge, asked, "clean"),
			"changed_files": max(world.changedFiles, len(world.files)),
			"head":          map[string]any{"ref": "feat/x", "sha": inTurn(world.restHead, asked, head)},
			"base":          map[string]any{"ref": "main", "sha": strings.Repeat("0", 40)}}
		asked++
		_ = json.NewEncoder(w).Encode(pr)
	})
	mux.HandleFunc("GET /repos/o/r/pulls/7/files", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, "[%s]", strings.Join(world.files, ","))
	})
	mux.HandleFunc("GET /repos/o/r/git/ref/heads/main", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"object":{"sha":%q}}`, world.base)
	})
	mux.HandleFunc("POST /graphql", func(w http.ResponseWriter, r *http.Request) {
		var call gqlCall
		_ = json.NewDecoder(r.Body).Decode(&call)
		if strings.Contains(call.Query, "reviewThreads(") {
			fmt.Fprint(w, data(`{"repository":{"pullRequest":{"reviewThreads":`+page(world.threads, call.Variables)+`}}}`))
			return
		}
		if call.Variables["first"] == nil { // ghm pr view
			fmt.Fprint(w, data(`{"repository":{"pullRequest":`+prViewNode+`}}`))
			return
		}
		fmt.Fprint(w, data(`{"repository":{"pullRequest":{"commits":{"nodes":[{"commit":{"oid":"`+head+`","statusCheckRollup":{"contexts":`+
			page(world.checks, call.Variables)+`}}}]}}}}`))
	})
	api := httptest.NewServer(mux)
	t.Cleanup(api.Close)
	o.api = api
	return o
}

type contextJSON struct {
	Number       int
	Title, Body  string
	State        string
	HeadSHA      string `json:"head_sha"`
	Mergeable    string `json:"mergeable_state"`
	Checks       map[string]int
	ChangedFiles int `json:"changed_files"`
	Files        []struct{ Path, Status string }
	Diff         string
	Conflicts    []string
	Comments     []struct {
		ID       string
		Comments []struct{ Body string }
	}
	Failures []struct {
		Checks      []failedCheckJSON
		FailedSteps []string `json:"failed_steps"`
		Note, Log   string
	}
	Truncated []struct{ Part, Command string }
}

func (c contextJSON) truncated() map[string]string {
	parts := map[string]string{}
	for _, t := range c.Truncated {
		parts[t.Part] = t.Command
	}
	return parts
}

func contextOf(t *testing.T, world contextWorld, args ...string) contextJSON {
	t.Helper()
	got := run(t, contextAPI(t, world), append([]string{"pr", "context", "7", "--json"}, args...)...)
	if got.code != output.OK || got.stderr != "" {
		t.Fatalf("got %d %s", got.code, got.stderr)
	}
	assertNoSecret(t, got)
	assertNoSignature(t, got)
	return decode[contextJSON](t, got.stdout)
}

func TestPRContextOfACleanPullRequest(t *testing.T) {
	githubRepo(t)

	c := contextOf(t, contextWorld{body: "Because.", files: []string{changedFileJSON("a.go", "modified", "@@ -1 +1 @@")},
		checks: []string{jobCheck("test", "SUCCESS", 1)}, threads: []string{reviewThread("T1", true), reviewThread("T2", false)}})

	if c.Number != 7 || c.Title != "Fix the thing" || c.Body != "Because." || c.State != "open" || c.HeadSHA != contextHead || c.Mergeable != "clean" {
		t.Errorf("got %+v", c)
	}
	if !reflect.DeepEqual(c.Checks, map[string]int{"pass": 1}) || len(c.Files) != 1 || c.Files[0].Path != "a.go" || c.Diff != "" {
		t.Errorf("checks %v, files %v, diff %q", c.Checks, c.Files, c.Diff)
	}
	if len(c.Comments) != 1 || c.Comments[0].ID != "T2" || c.Comments[0].Comments[0].Body != "Rename T2" {
		t.Errorf("comments = %+v, want the unresolved thread", c.Comments)
	}
	if c.Conflicts == nil || len(c.Conflicts)+len(c.Failures) != 0 {
		t.Errorf("conflicts %v, failures %v, want none", c.Conflicts, c.Failures)
	}
	if want := map[string]string{"diff": `ghm api repos/o/r/pulls/7 -H "Accept: application/vnd.github.diff"`}; !reflect.DeepEqual(c.truncated(), want) {
		t.Errorf("truncated = %v, want %v", c.truncated(), want)
	}
}

func TestPRContextGroupsChecksThatFailedInTheSameWay(t *testing.T) {
	githubRepo(t)
	failed := func(seconds, rule string) fakeJob {
		return fakeJob{steps: failedStep, log: logOf("--- FAIL: TestX ("+seconds+"s)", "    x_test.go:1: bad", "FAIL\texample.com/a\t"+seconds+"s", "make: *** ["+rule+"test] Error 1")}
	}
	c := contextOf(t, contextWorld{
		jobs: map[int]fakeJob{1: {steps: failedStep, log: logOf("##[error]The operation was canceled.")}, 2: failed("0.04", "Makefile:22: "), 3: failed("10.2", ""),
			4: {steps: failedStep, log: logOf("another cause")}},
		checks: []string{jobCheck("stopped", "CANCELLED", 1), jobCheck("linux", "FAILURE", 2), jobCheck("macos", "FAILURE", 3), jobCheck("lint", "FAILURE", 4),
			commitStatus("cla", "ERROR", false), commitStatus("cov", "ERROR", false)},
	})

	var got []string
	for _, f := range c.Failures {
		var names []string
		for _, check := range f.Checks {
			names = append(names, check.Name)
			if check.DetailsURL == "" || check.State == "" {
				t.Errorf("%s has no state or URL", check.Name)
			}
		}
		got = append(got, strings.Join(names, "+"))
	}
	if want := []string{"linux+macos", "lint", "cla", "cov", "stopped"}; !reflect.DeepEqual(got, want) {
		t.Errorf("failures = %v, want %v", got, want)
	}
	if log := c.Failures[0].Log; !strings.Contains(log, "x_test.go:1: bad") || strings.Count(log, "TestX") != 1 {
		t.Errorf("log = %q", log)
	}
	if c.truncated()["failures"] != "ghm ci logs 7 -R o/r --full" {
		t.Errorf("truncated = %v", c.truncated())
	}
}

// conflictRepo makes the test's repository hold a commit base and a commit
// head that both change files.
func conflictRepo(t *testing.T, files ...string) (base, head string) {
	t.Helper()
	githubRepo(t, commitArgs("root"))
	root := gitOut(t, "rev-parse", "HEAD")
	commit := func(content string) string {
		for _, f := range files {
			writeFile(t, f, content)
		}
		gitOut(t, "add", ".")
		gitOut(t, commitArgs(content)...)
		sha := gitOut(t, "rev-parse", "HEAD")
		gitOut(t, "reset", "-q", "--hard", root)
		return sha
	}
	return commit("base\n"), commit("head\n")
}

func TestPRContextListsConflictsItCanFind(t *testing.T) {
	base, _ := conflictRepo(t, "a.txt")
	missing := strings.Repeat("1", 40)
	for _, tt := range []struct {
		name, base, state string
		merge             []string
		known             bool
	}{
		{"GitHub sees no conflict", missing, "open", []string{"clean"}, true},
		{"base commit not here", missing, "open", []string{"dirty"}, false},
		{"head commit not here", base, "open", []string{"dirty"}, false},
		{"GitHub does not know", missing, "open", []string{"unknown"}, false},
		{"GitHub knows when asked again", missing, "open", []string{"unknown", "clean"}, true},
		{"closed", missing, "closed", []string{"unknown"}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := contextOf(t, contextWorld{state: tt.state, merge: tt.merge, base: tt.base})

			command, cut := c.truncated()["conflicts"]
			if len(c.Conflicts) != 0 || (c.Conflicts != nil) != tt.known || cut == tt.known {
				t.Errorf("conflicts = %v, truncated %q, want known %t", c.Conflicts, command, tt.known)
			}
			want := fmt.Sprintf("git fetch https://github.com/o/r %s %s && git merge-tree --write-tree --name-only --no-messages %[1]s %[2]s", tt.base, contextHead)
			if !tt.known && command != want {
				t.Errorf("command = %q, want %q", command, want)
			}
		})
	}
}

func TestPRContextDoesNotMixTwoHeads(t *testing.T) {
	githubRepo(t)
	old := strings.Repeat("3", 40)

	caughtUp := contextOf(t, contextWorld{restHead: []string{old, contextHead}, merge: []string{"dirty", "clean"}})
	behind := contextOf(t, contextWorld{restHead: []string{old}, merge: []string{"clean"}})

	if caughtUp.HeadSHA != contextHead || caughtUp.Mergeable != "clean" {
		t.Errorf("after REST caught up: got %s %s", caughtUp.HeadSHA, caughtUp.Mergeable)
	}
	if behind.HeadSHA != contextHead || behind.Mergeable != "unknown" {
		t.Errorf("while REST is behind: got %s %s, want unknown", behind.HeadSHA, behind.Mergeable)
	}
}

func TestPRContextFindsConflictsInTheLocalRepository(t *testing.T) {
	base, head := conflictRepo(t, "a.txt")

	for _, state := range []string{"dirty", "unknown"} {
		c := contextOf(t, contextWorld{merge: []string{state}, base: base, head: head})

		if _, cut := c.truncated()["conflicts"]; cut || !reflect.DeepEqual(c.Conflicts, []string{"a.txt"}) {
			t.Errorf("%s: conflicts = %v, truncated %v", state, c.Conflicts, c.Truncated)
		}
	}
	// GitHub and git disagree, so neither is the answer.
	c := contextOf(t, contextWorld{merge: []string{"dirty"}, base: base, head: base})
	if _, cut := c.truncated()["conflicts"]; !cut || c.Conflicts != nil {
		t.Errorf("conflicts = %v, truncated %v, want unknown", c.Conflicts, c.Truncated)
	}
}

func threadOf(bodies ...string) string {
	comments := make([]string, len(bodies))
	for i, b := range bodies {
		comments[i] = `{"author":{"login":"rev"},"createdAt":"2026-01-01T00:00:00Z","url":"u","body":` + jsonString(b) + `}`
	}
	return `{"id":"T","path":"a.go","line":null,"comments":{"nodes":[` + strings.Join(comments, ",") + `]}}`
}

// tooMuch goes over every limit, except for conflicts.
func tooMuch() contextWorld {
	world := contextWorld{body: strings.Repeat("é", 5000), changedFiles: 150, jobs: map[int]fakeJob{}, threads: []string{threadOf(append(numbered("c", 7), strings.Repeat("x", 1100))...)}}
	for i := range 100 {
		world.files = append(world.files, changedFileJSON(fmt.Sprintf("f%d.go", i), "modified", lines(numbered("+", 20))))
	}
	for range 24 {
		world.threads = append(world.threads, threadOf("short"))
	}
	for i := range 12 {
		world.jobs[i+1] = fakeJob{steps: failedStep, log: logOf(numbered(fmt.Sprintf("job %d line ", i), 60)...)}
		world.checks = append(world.checks, jobCheck(fmt.Sprintf("job%d", i), "FAILURE", i+1))
	}
	return world
}

func TestPRContextLimitsEachPart(t *testing.T) {
	githubRepo(t)

	c := contextOf(t, tooMuch(), "--diff")

	if c.Body != strings.Repeat("é", 4000)+"…" {
		t.Errorf("body has %d characters", len([]rune(c.Body)))
	}
	if diff := strings.Split(c.Diff, "\n"); len(c.Files) != 100 || c.ChangedFiles != 150 || len(diff) != 1000 || diff[0] != "diff --git a/f0.go b/f0.go" || diff[999] != "... 1101 more lines" {
		t.Errorf("%d of %d files, %d lines of diff", len(c.Files), c.ChangedFiles, len(diff))
	}
	var bodies []string
	for _, m := range c.Comments[0].Comments {
		bodies = append(bodies, m.Body)
	}
	if want := []string{"c1", "c5", "c6", "c7", strings.Repeat("x", 1000) + "…"}; len(c.Comments) != 20 || !reflect.DeepEqual(bodies, want) {
		t.Errorf("%d threads, the first with %.40q", len(c.Comments), bodies)
	}
	if len(c.Failures) != 10 || len(strings.Split(c.Failures[0].Log, "\n")) != 50 {
		t.Errorf("%d failures", len(c.Failures))
	}
	for _, part := range []string{"body", "files", "diff", "comments", "failures"} {
		if c.truncated()[part] == "" {
			t.Errorf("truncated = %v, want %s", c.truncated(), part)
		}
	}
	if c := contextOf(t, tooMuch(), "--log-lines", "7"); len(strings.Split(c.Failures[0].Log, "\n")) != 7 {
		t.Errorf("--log-lines 7: got %q", c.Failures[0].Log)
	}
}

func TestPRContextNamesOnlyCommandsThatWork(t *testing.T) {
	githubRepo(t)
	world := tooMuch()

	for part, command := range contextOf(t, world).truncated() {
		argv, err := exec.Command("sh", "-c", "set -- "+command+`; printf '%s\0' "$@"`).Output()
		if err != nil {
			t.Fatalf("%s: %v", command, err)
		}
		args := strings.Split(strings.TrimSuffix(string(argv), "\x00"), "\x00")

		got := run(t, contextAPI(t, world), args[1:]...)

		if args[0] != "ghm" || got.code != output.OK {
			t.Errorf("%s: %s: got %d %s", part, command, got.code, got.stderr)
		}
	}
}

func TestPRContextDiffIsWholeWhenGitHubGivesEveryPatch(t *testing.T) {
	githubRepo(t)
	renamed := `{"filename":"new.go","previous_filename":"old.go","status":"renamed"}`

	whole := contextOf(t, contextWorld{files: []string{changedFileJSON("a.go", "modified", "@@ -1 +1 @@\n-a\n+b"), renamed}}, "--diff")
	binary := contextOf(t, contextWorld{files: []string{changedFileJSON("a.png", "added", "")}}, "--diff")

	if want := "diff --git a/a.go b/a.go\n@@ -1 +1 @@\n-a\n+b\ndiff --git a/old.go b/new.go"; whole.Diff != want || len(whole.Truncated) != 0 {
		t.Errorf("got %q, truncated %v", whole.Diff, whole.Truncated)
	}
	if binary.truncated()["diff"] == "" || !strings.Contains(binary.Diff, "no patch") {
		t.Errorf("binary file: got %q, truncated %v", binary.Diff, binary.Truncated)
	}
}

func TestPRContextForAPerson(t *testing.T) {
	githubRepo(t)
	api := contextAPI(t, contextWorld{body: "Because.", files: []string{changedFileJSON("a.go", "modified", "@@")}, merge: []string{"dirty"}, base: contextHead,
		jobs: map[int]fakeJob{1: {steps: failedStep, log: logOf("the cause")}}, checks: []string{jobCheck("test", "FAILURE", 1)}, threads: []string{reviewThread("T1", false)}})

	got := run(t, api, "pr", "context", "7")

	want := "number:\t7\ntitle:\tFix the thing\nstate:\topen\nurl:\thttps://github.com/o/r/pull/7\nbase:\tmain\nhead:\tfeat/x\nhead_sha:\t" + contextHead +
		"\nmergeable_state:\tdirty\nconflicts:\tunknown\nchecks:\t1 fail\nchanged_files:\t1\n--\nBecause.\n--\nmodified\t+2 -1\ta.go\n" +
		"--\nunresolved:\tmain.go:12\nrev\thttps://github.com/o/r/pull/7#discussion_T1\nRename T1\n" +
		"--\nfailed:\ttest\tFAILURE\thttps://github.com/o/r/actions/runs/1/job/1\nfailed_steps:\tRun make check\n\nthe cause\n--\n"
	if got.code != output.OK || !strings.HasPrefix(got.stdout, want) {
		t.Fatalf("got %d\n%s\n%s\nwant prefix\n%s", got.code, got.stdout, got.stderr, want)
	}
	if rest := strings.TrimPrefix(got.stdout, want); !strings.HasPrefix(rest, "truncated:\tdiff\tghm api ") || !strings.Contains(rest, "truncated:\tconflicts\tgit fetch ") {
		t.Errorf("got %q", rest)
	}
}

func TestPRContextRejectsALineLimitBelowOne(t *testing.T) {
	githubRepo(t)

	if got := run(t, opts{}, "pr", "context", "7", "--log-lines", "0"); got.code != output.Usage || !strings.Contains(got.stderr, "--log-lines") {
		t.Errorf("got %d %q", got.code, got.stderr)
	}
}

func TestPRContextLimitsConflicts(t *testing.T) {
	base, head := conflictRepo(t, numbered("f", 51)...)

	c := contextOf(t, contextWorld{merge: []string{"dirty"}, base: base, head: head})

	if len(c.Conflicts) != 50 || !strings.Contains(c.truncated()["conflicts"], "git merge-tree") {
		t.Errorf("%d conflicts, truncated %v", len(c.Conflicts), c.truncated())
	}
}
