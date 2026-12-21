package commands_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

// stackMerge runs stack merge --json with args.
func stackMerge(t *testing.T, w *mergeWorld, args ...string) (result, mergeOutcome, *fakeREST) {
	t.Helper()
	api := mergeAPI(t, w)
	got := run(t, opts{api: api.Server, clock: &fakeClock{}}, append([]string{"stack", "merge", "--json"}, args...)...)
	if got.stdout == "" {
		return got, mergeOutcome{}, api
	}
	return got, decode[mergeOutcome](t, got.stdout), api
}

func asyncMergeOf(number int, method string) string {
	return fmt.Sprintf(`PUT /repos/o/r/pulls/%d/merge-async {"merge_action":"direct_merge","merge_method":"%s","sha":"%s"}`, number, method, shaOf(number))
}

func TestStackMerge(t *testing.T) {
	tests := []struct {
		name   string
		args   []string
		method string
	}{
		{"number", []string{"6", "--squash", "--yes"}, "squash"},
		{"--merge-method", []string{"6", "--merge-method", "rebase", "--yes"}, "rebase"},
		{"#number and -y", []string{"#6", "--merge", "-y"}, "merge"},
		{"URL", []string{"https://github.com/o/r/pull/6", "--squash", "--yes"}, "squash"},
		{"branch", []string{"b6", "--squash", "--yes"}, "squash"},
	}
	for _, tt := range tests {
		// A # in the name would end the path of the credential helper in git config.
		t.Run(strings.ReplaceAll(tt.name, "#", ""), func(t *testing.T) {
			githubRepo(t)
			w := stackOf(4, 5, 6, 7)
			w.pr(4).state = "MERGED"

			got, o, api := stackMerge(t, w, tt.args...)

			if want := []string{asyncMergeOf(6, tt.method)}; got.code != output.OK || !slices.Equal(api.Writes(), want) {
				t.Errorf("got %d %q, sent %q, want %q", got.code, got.stderr, api.Writes(), want)
			}
			if o.State != "merged" || o.SHA != mergeSHA || o.Base != "main" || o.Method != tt.method || o.Number != 6 || !slices.Equal(o.numbers(), []int{5, 6}) {
				t.Errorf("got %+v", o)
			}
			if strings.Contains(got.stdout, "deleted_branches") || strings.Contains(got.stdout, "switched_to") {
				t.Errorf("stack merge deletes no branch, but says %s", got.stdout)
			}
			if log := auditLog(t); len(log) != 1 || log[0]["target"] != "#5 #6" || log[0]["error"] != nil {
				t.Errorf("audit log = %v", log)
			}
		})
	}
}

func TestStackMergeOfAStackNumberMergesItAll(t *testing.T) {
	githubRepo(t)
	w := stackOf(5, 6, 7)
	w.stackNumber = 9

	got, o, api := stackMerge(t, w, "9", "--squash", "--yes")

	if want := []string{asyncMergeOf(7, "squash")}; got.code != output.OK || !slices.Equal(api.Writes(), want) || !slices.Equal(o.numbers(), []int{5, 6, 7}) {
		t.Errorf("got %d %q %+v, sent %q", got.code, got.stderr, o, api.Writes())
	}
	if c, ok := api.Find("GET", "/repos/o/r/stacks/9"); !ok || c.Header.Get("X-GitHub-Api-Version") != "2026-03-10" {
		t.Errorf("read the stack: %t, with version %q", ok, c.Header.Get("X-GitHub-Api-Version"))
	}
}

func TestStackMergeNeedsAPullRequestInAStack(t *testing.T) {
	stacked := func() *mergeWorld { w := stackOf(5, 6); w.stackNumber = 9; return w }
	tests := []struct {
		name  string
		world *mergeWorld
		arg   string
		kind  string
		// stack is whether a stack of the number was looked for.
		stack bool
	}{
		{"a pull request in no stack", &mergeWorld{prs: []*worldPR{openPR(7)}}, "7", "not_in_stack", false},
		{"a number of neither", stacked(), "8", "not_found", true},
		{"the URL of a stack's number", stacked(), "https://github.com/o/r/pull/9", "not_found", false},
		{"a branch without a pull request", stacked(), "nope", "not_found", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)

			got, _, api := stackMerge(t, tt.world, tt.arg, "--squash", "--yes")

			if e := jsonError(t, got.stderr); got.code != output.NotFound || e["kind"] != tt.kind {
				t.Errorf("got %d %v", got.code, e)
			}
			if _, looked := api.Find("GET", "/repos/o/r/stacks/"+strings.TrimPrefix(tt.arg, "https://github.com/o/r/pull/")); looked != tt.stack {
				t.Errorf("looked for a stack: %t, want %t", looked, tt.stack)
			}
			if len(api.Writes()) != 0 || len(auditLog(t)) != 0 {
				t.Errorf("sent %q", api.Writes())
			}
		})
	}
}

func TestStackMergeNeedsConsentAndAMethod(t *testing.T) {
	tests := []struct {
		name string
		args []string
		kind string
		says string
	}{
		{"no --yes", []string{"6", "--squash"}, "confirmation_required", "--yes"},
		{"no method", []string{"6", "--yes"}, "usage", "--squash"},
		{"an unknown method", []string{"6", "--yes", "--merge-method", "fast"}, "usage", "fast"},
		{"two methods", []string{"6", "--yes", "--squash", "--merge-method", "rebase"}, "usage", "merge-method"},
		{"no pull request", []string{"--yes", "--squash"}, "usage", "arg"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)

			got, _, api := stackMerge(t, stackOf(5, 6), tt.args...)

			e := jsonError(t, got.stderr)
			if got.code != output.Usage || e["kind"] != tt.kind || !strings.Contains(fmt.Sprint(e["message"], e["hint"]), tt.says) {
				t.Errorf("got %d %v", got.code, e)
			}
			if len(api.Writes()) != 0 {
				t.Errorf("sent %q", api.Writes())
			}
		})
	}
}

func TestStackMergeAsksAtTheTerminal(t *testing.T) {
	githubRepo(t)
	api := mergeAPI(t, stackOf(5, 6, 7))

	got := run(t, opts{api: api.Server, clock: &fakeClock{}, stdin: "2\ny\n", interactive: true}, "stack", "merge", "6")

	want := "How should pull request #6 merge?\n  1. merge\n  2. squash\n  3. rebase\nNumber: " +
		"Merge into main (squash):\n  #5 Title 5 (b5 at 5555555)\n  #6 Title 6 (b6 at 6666666)\nThis cannot be undone. Continue? [y/N] "
	if got.code != output.OK || got.stderr != want || !slices.Equal(api.Writes(), []string{asyncMergeOf(6, "squash")}) {
		t.Errorf("got %d, sent %q, stderr\n%s\nwant\n%s", got.code, api.Writes(), got.stderr, want)
	}
	if want := "state:\tmerged\npull_requests:\t#5 #6\nbase:\tmain\nmethod:\tsquash\nsha:\t" + mergeSHA + "\n"; got.stdout != want {
		t.Errorf("stdout = %q, want %q", got.stdout, want)
	}
}

func TestStackMergeDryRun(t *testing.T) {
	githubRepo(t)
	api := mergeAPI(t, stackOf(5, 6, 7))

	got := run(t, opts{api: api.Server}, "stack", "merge", "6", "--squash", "--dry-run", "--json")

	want := `{"operations":[{"method":"PUT","path":"/repos/o/r/pulls/6/merge-async","body":{"merge_method":"squash","merge_action":"direct_merge","sha":"` + shaOf(6) + `"}}],` +
		`"summary":{"state":"merged","method":"squash","base":"main","pull_requests":[` +
		`{"number":5,"title":"Title 5","url":"https://github.com/o/r/pull/5","branch":"b5","head_sha":"` + shaOf(5) + `"},` +
		`{"number":6,"title":"Title 6","url":"https://github.com/o/r/pull/6","branch":"b6","head_sha":"` + shaOf(6) + `"}],"warnings":[]}}` + "\n"
	if got.code != output.OK || got.stdout != want || got.stderr != "" {
		t.Errorf("got %d %q\n%s\nwant\n%s", got.code, got.stderr, got.stdout, want)
	}
	if len(api.Writes()) != 0 || len(auditLog(t)) != 0 {
		t.Errorf("sent %q, logged %v", api.Writes(), auditLog(t))
	}
}

func TestStackMergeOfAMergedStackWritesNothing(t *testing.T) {
	githubRepo(t)
	w := stackOf(5, 6)
	w.pr(5).state, w.pr(6).state = "MERGED", "MERGED"

	got, o, api := stackMerge(t, w, "6", "--yes")

	if got.code != output.OK || !o.AlreadyMerged || o.State != "merged" || len(api.Writes()) != 0 || len(auditLog(t)) != 0 {
		t.Errorf("got %d %q %+v, sent %q", got.code, got.stderr, o, api.Writes())
	}
}

// The queue picks the method, as with gh stack merge.
func TestStackMergeIntoAMergeQueue(t *testing.T) {
	githubRepo(t)
	w := stackOf(6, 7)
	w.queue, w.polls = true, []string{`{"status":"enqueued","details":{"message":"Pull request was added to the merge queue."}}`}

	got, o, api := stackMerge(t, w, "7", "--squash", "--yes")

	if want := []string{`PUT /repos/o/r/pulls/7/merge-async {"merge_action":"merge_queue","sha":"` + shaOf(7) + `"}`}; got.code != output.OK ||
		o.State != "queued" || !slices.Equal(api.Writes(), want) || len(o.Warnings) != 1 || !strings.Contains(o.Warnings[0], "merge queue") {
		t.Errorf("got %d %q %+v, sent %q", got.code, got.stderr, o, api.Writes())
	}
}

func TestStackMergeTakesTheFlagsOfGhStack(t *testing.T) {
	got := run(t, opts{}, "stack", "merge", "--help")
	for _, flag := range []string{"--merge ", "--squash", "--rebase", "--merge-method", "-y, --yes", "--dry-run", "--json"} {
		if !strings.Contains(got.stdout, flag) {
			t.Errorf("help lacks %s", flag)
		}
	}
}
