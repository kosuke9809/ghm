package commands_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kosuke9809/ghm/internal/output"
)

// mergeWorld is what GitHub knows about the open pull requests of o/r. They
// are one stack, the lowest first, when stacked is set.
type mergeWorld struct {
	mu      sync.Mutex
	prs     []*worldPR
	stacked bool
	// stackNumber, when stacked, is the number that names the stack.
	stackNumber int
	// branches are those on GitHub, by the commit they are at. A pull
	// request's branch is there unless it is listed as "".
	branches map[string]string
	// squashOnly, noAutoMerge and queue are settings of the repository.
	squashOnly, noAutoMerge, queue bool
	// put answers the request to merge. By default it merges.
	put func(*mergeWorld, restCall) (int, string)
	// polls are the answers to GET merge-async/u1, the last one for good.
	polls []string
	// status, when set, is the merge state of each open pull request.
	status func() string
	// del answers DELETE of a branch. By default it deletes.
	del func(*mergeWorld, string) (int, string)
}

type worldPR struct {
	number                int
	title                 string
	head, base, sha       string
	state, status, review string
	draft, fork, inQueue  bool
	// checks are the GraphQL contexts of the head commit.
	checks string
}

const mergeSHA = "9999999999999999999999999999999999999999"

func shaOf(number int) string { return strings.Repeat(strconv.Itoa(number), 40)[:40] }

func openPR(number int, change ...func(*worldPR)) *worldPR {
	p := &worldPR{number: number, head: fmt.Sprintf("b%d", number), base: "main", sha: shaOf(number), state: "OPEN", status: "CLEAN",
		title: fmt.Sprintf("Title %d", number)}
	for _, c := range change {
		c(p)
	}
	return p
}

// stackOf is a stack of pull requests with these numbers on main.
func stackOf(numbers ...int) *mergeWorld {
	w := &mergeWorld{stacked: true, polls: []string{asyncDone}}
	base := "main"
	for _, n := range numbers {
		p := openPR(n)
		p.base, base = base, p.head
		w.prs = append(w.prs, p)
	}
	return w
}

func (w *mergeWorld) pr(number int) *worldPR {
	i := slices.IndexFunc(w.prs, func(p *worldPR) bool { return p.number == number })
	return w.prs[i]
}

// What GitHub answers to asynchronous merges.
const (
	asyncAccepted = `{"status":"pending","details":{"message":"Merge request enqueued.","uuid":"u1","merge_method":"squash","merge_action":"direct_merge","expected_head_sha":"` + "%s" + `"}}`
	asyncRunning  = `{"status":"pending","details":{"message":"Merge request is in progress.","uuid":"u1"}}`
	asyncDone     = `{"status":"merged","details":{"message":"Pull request was merged.","sha":"` + mergeSHA + `"}}`
)

func asyncFailedWith(message string) string {
	return `{"status":"failed","details":{"message":"` + message + `"}}`
}

func (w *mergeWorld) merge(number int) {
	for _, p := range w.prs {
		if p.state == "OPEN" && (p.number == number || w.stacked) {
			p.state, p.status = "MERGED", "UNKNOWN"
		}
		if p.number == number {
			return
		}
	}
}

func (w *mergeWorld) branch(name string) string {
	if sha, ok := w.branches[name]; ok {
		return sha
	}
	for _, p := range w.prs {
		if p.head == name {
			return p.sha
		}
	}
	return ""
}

func (w *mergeWorld) json(p *worldPR) map[string]any {
	if w.status != nil && p.state == "OPEN" {
		p.status = w.status()
	}
	return map[string]any{"id": fmt.Sprintf("PR_%d", p.number), "number": p.number, "title": p.title, "state": p.state, "isDraft": p.draft,
		"url": fmt.Sprintf("https://github.com/o/r/pull/%d", p.number), "mergeStateStatus": p.status, "reviewDecision": p.review,
		"headRefName": p.head, "headRefOid": p.sha, "baseRefName": p.base, "isMergeQueueEnabled": w.queue, "isCrossRepository": p.fork}
}

func (w *mergeWorld) graphQL(t *testing.T, call gqlCall) string {
	t.Helper()
	number := func() int { return int(call.Variables["number"].(float64)) }
	switch q := call.Query; {
	case strings.Contains(q, "enablePullRequestAutoMerge"):
		return data(`{"enablePullRequestAutoMerge":{"pullRequest":{"isInMergeQueue":` + strconv.FormatBool(w.queue) + `}}}`)
	case strings.Contains(q, "mergeCommitAllowed"):
		if !slices.ContainsFunc(w.prs, func(p *worldPR) bool { return p.number == number() }) {
			return gqlError("NOT_FOUND")
		}
		p := w.json(w.pr(number()))
		p["isInMergeQueue"], p["mergeCommit"] = w.pr(number()).inQueue, nil
		if p["state"] == "MERGED" {
			p["mergeCommit"] = map[string]any{"oid": mergeSHA}
		}
		if w.stacked {
			nodes := []any{}
			for i, other := range slices.Backward(w.prs) {
				nodes = append(nodes, map[string]any{"position": i + 1, "pullRequest": w.json(other)})
			}
			p["stack"] = map[string]any{"baseRefName": "main", "entries": map[string]any{"nodes": nodes}}
		}
		b, _ := json.Marshal(map[string]any{"repository": map[string]any{
			"mergeCommitAllowed": !w.squashOnly, "squashMergeAllowed": true, "rebaseMergeAllowed": !w.squashOnly, "autoMergeAllowed": !w.noAutoMerge,
			"defaultBranchRef": map[string]any{"name": "main"}, "pullRequest": p}})
		return data(string(b))
	case strings.Contains(q, "statusCheckRollup"):
		return data(`{"repository":{"pullRequest":{"commits":{"nodes":[{"commit":{"oid":"x","statusCheckRollup":{"contexts":{"nodes":[` +
			w.pr(number()).checks + `]}}}}]}}}}`)
	case strings.Contains(q, "qualifiedName"):
		name := call.Variables["branch"].(string)
		into, from := []any{}, []any{}
		for _, p := range w.prs {
			if p.state == "OPEN" && p.base == name {
				into = append(into, map[string]any{"number": p.number})
			}
			if p.state == "OPEN" && p.head == name {
				from = append(from, map[string]any{"number": p.number, "isCrossRepository": p.fork})
			}
		}
		var ref any
		if sha := w.branch(name); sha != "" {
			ref = map[string]any{"target": map[string]any{"oid": sha}}
		}
		b, _ := json.Marshal(map[string]any{"repository": map[string]any{"ref": ref,
			"into": map[string]any{"nodes": into}, "from": map[string]any{"nodes": from}}})
		return data(string(b))
	case strings.Contains(q, "headRefName:$head"):
		nodes := []any{}
		for _, p := range w.prs {
			if p.head == call.Variables["head"] {
				nodes = append(nodes, map[string]any{"number": p.number, "state": p.state})
			}
		}
		b, _ := json.Marshal(map[string]any{"repository": map[string]any{"pullRequests": map[string]any{"nodes": nodes}}})
		return data(string(b))
	}
	t.Errorf("unexpected query %s", call.Query)
	return data("null")
}

func mergeAPI(t *testing.T, w *mergeWorld) *fakeREST {
	t.Helper()
	if w.branches == nil {
		w.branches = map[string]string{}
	}
	locked := func(respond route) route {
		return func(c restCall) (int, string) {
			w.mu.Lock()
			defer w.mu.Unlock()
			return respond(c)
		}
	}
	number := func(c restCall) int {
		n, _ := strconv.Atoi(strings.Split(c.Path, "/")[5])
		return n
	}
	polled := 0
	return restAPI(t, map[string]route{
		"POST /graphql": locked(func(c restCall) (int, string) {
			return http.StatusOK, w.graphQL(t, decode[gqlCall](t, c.Body))
		}),
		"PUT /repos/o/r/pulls/{n}/merge": locked(func(c restCall) (int, string) {
			if w.put != nil {
				return w.put(w, c)
			}
			w.merge(number(c))
			return http.StatusOK, `{"sha":"` + mergeSHA + `","merged":true,"message":"Pull Request successfully merged"}`
		}),
		"PUT /repos/o/r/pulls/{n}/merge-async": locked(func(c restCall) (int, string) {
			if w.put != nil {
				return w.put(w, c)
			}
			return http.StatusAccepted, fmt.Sprintf(asyncAccepted, w.pr(number(c)).sha)
		}),
		"GET /repos/o/r/stacks/{n}": locked(func(c restCall) (int, string) {
			if !w.stacked || number(c) != w.stackNumber {
				return http.StatusNotFound, `{"message":"Not Found"}`
			}
			entries := []any{}
			for _, p := range w.prs {
				entries = append(entries, map[string]any{"number": p.number, "state": strings.ToLower(p.state)})
			}
			b, _ := json.Marshal(map[string]any{"number": w.stackNumber, "base": map[string]any{"ref": "main"}, "pull_requests": entries})
			return http.StatusOK, string(b)
		}),
		"GET /repos/o/r/pulls/{n}/merge-async/u1": locked(func(c restCall) (int, string) {
			answer := w.polls[min(polled, len(w.polls)-1)]
			polled++
			if answer == asyncDone {
				w.merge(number(c))
			}
			return http.StatusOK, answer
		}),
		"DELETE /repos/o/r/git/refs/heads/": locked(func(c restCall) (int, string) {
			name := strings.TrimPrefix(c.Path, "/repos/o/r/git/refs/heads/")
			if w.del != nil {
				return w.del(w, name)
			}
			w.branches[name] = ""
			return http.StatusNoContent, ""
		}),
	})
}

// mutations are the variables of the GraphQL mutations sent.
func (f *fakeREST) mutations() []map[string]any {
	var inputs []map[string]any
	for _, c := range f.Calls() {
		var call gqlCall
		if c.Path == "/graphql" && json.Unmarshal([]byte(c.Body), &call) == nil && strings.HasPrefix(call.Query, "mutation") {
			inputs = append(inputs, call.Variables["input"].(map[string]any))
		}
	}
	return inputs
}

type mergeOutcome struct {
	Number        int
	URL           string
	State         string
	AlreadyMerged bool           `json:"already_merged"`
	PullRequests  []mergedPRJSON `json:"pull_requests"`
	Base, Method  string
	SHA           string
	Deleted       []deletedJSON `json:"deleted_branches"`
	SwitchedTo    string        `json:"switched_to"`
	Warnings      []string
}

type mergedPRJSON struct {
	Number     int
	Title, URL string
	Branch     string
	HeadSHA    string `json:"head_sha"`
}

type deletedJSON struct {
	Name          string
	Remote, Local bool
}

func (o mergeOutcome) numbers() []int {
	var ns []int
	for _, p := range o.PullRequests {
		ns = append(ns, p.Number)
	}
	return ns
}

// prMerge runs pr merge --json --yes with args.
func prMerge(t *testing.T, w *mergeWorld, args ...string) (result, mergeOutcome, *fakeREST) {
	t.Helper()
	api := mergeAPI(t, w)
	got := run(t, opts{api: api.Server, clock: &fakeClock{}}, append([]string{"pr", "merge", "--json", "--yes"}, args...)...)
	if got.stdout == "" {
		return got, mergeOutcome{}, api
	}
	return got, decode[mergeOutcome](t, got.stdout), api
}

func TestPRMerge(t *testing.T) {
	tests := []struct {
		args []string
		body string
	}{
		{[]string{"--merge"}, `{"merge_method":"merge","sha":"` + shaOf(7) + `"}`},
		{[]string{"--rebase"}, `{"merge_method":"rebase","sha":"` + shaOf(7) + `"}`},
		{[]string{"-s", "-t", "Subject", "-b", "Body"}, `{"commit_message":"Body","commit_title":"Subject","merge_method":"squash","sha":"` + shaOf(7) + `"}`},
		{[]string{"-m", "--body", ""}, `{"commit_message":"","merge_method":"merge","sha":"` + shaOf(7) + `"}`},
		// GitHub would refuse to enable auto-merge for what can merge now.
		{[]string{"-m", "--auto"}, `{"merge_method":"merge","sha":"` + shaOf(7) + `"}`},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			githubRepo(t)

			got, o, api := prMerge(t, &mergeWorld{prs: []*worldPR{openPR(7)}}, append(tt.args, "7")...)

			if want := []string{"PUT /repos/o/r/pulls/7/merge " + tt.body}; got.code != output.OK || got.stderr != "" || !slices.Equal(api.Writes(), want) {
				t.Errorf("got %d %q, sent %q, want %q", got.code, got.stderr, api.Writes(), want)
			}
			want := mergeOutcome{Number: 7, URL: "https://github.com/o/r/pull/7", State: "merged", Base: "main", Method: o.Method, SHA: mergeSHA,
				PullRequests: []mergedPRJSON{{7, "Title 7", "https://github.com/o/r/pull/7", "b7", shaOf(7)}}, Deleted: []deletedJSON{}, Warnings: []string{}}
			if !reflect.DeepEqual(o, want) {
				t.Errorf("got %+v, want %+v", o, want)
			}
			log := auditLog(t)
			if len(log) != 1 || log[0]["repo"] != "o/r" || log[0]["target"] != "#7" ||
				!reflect.DeepEqual(log[0]["result"], map[string]any{"status": 200.0, "url": "https://github.com/o/r/pull/7"}) {
				t.Errorf("audit log = %v", log)
			}
		})
	}
}

func TestPRMergePrintsForAPerson(t *testing.T) {
	githubRepo(t)
	api := mergeAPI(t, stackOf(5, 6))

	got := run(t, opts{api: api.Server, clock: &fakeClock{}}, "pr", "merge", "6", "--squash", "--yes")

	want := "state:\tmerged\npull_requests:\t#5 #6\nbase:\tmain\nmethod:\tsquash\nsha:\t" + mergeSHA + "\ndeleted_branches:\t\n"
	if got.code != output.OK || got.stdout != want {
		t.Errorf("got %d %q %q, want %q", got.code, got.stdout, got.stderr, want)
	}
}

func TestPRMergeNeedsConsentAndAMethod(t *testing.T) {
	tests := []struct {
		name string
		args []string
		kind string
		says string
	}{
		{"no --yes", []string{"7", "--merge"}, "confirmation_required", "--yes"},
		{"no method", []string{"7", "--yes"}, "usage", "--squash"},
		{"a method the repository does not allow", []string{"7", "--yes", "--rebase"}, "method_not_allowed", "--rebase"},
		{"two methods", []string{"7", "--yes", "--rebase", "--merge"}, "usage", "merge"},
		{"-R without a pull request", []string{"-R", "o/r", "--yes", "--squash"}, "usage", "-R"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			api := mergeAPI(t, &mergeWorld{prs: []*worldPR{openPR(7)}, squashOnly: true})

			got := run(t, opts{api: api.Server}, append([]string{"pr", "merge", "--json"}, tt.args...)...)

			e := jsonError(t, got.stderr)
			if got.code != output.Usage || e["kind"] != tt.kind || !strings.Contains(fmt.Sprint(e["message"], e["hint"]), tt.says) {
				t.Errorf("got %d %v", got.code, e)
			}
			if w := api.Writes(); len(w) != 0 {
				t.Errorf("sent %q", w)
			}
		})
	}
}

func TestPRMergeAsksAtTheTerminal(t *testing.T) {
	question := "Merge into main (squash):\n  #5 Title 5 (b5 at 5555555)\n  #6 Title 6 (b6 at 6666666)\nThis cannot be undone. Continue? [y/N] "
	methods := "How should pull request #6 merge?\n  1. merge\n  2. squash\n  3. rebase\nNumber: "
	tests := []struct {
		name, stdin, stderr string
		args                []string
		code                output.ExitCode
		writes              int
	}{
		{"yes", "y\n", question, []string{"--squash"}, output.OK, 1},
		{"no", "n\n", question + "cancelled\n", []string{"--squash"}, output.Usage, 0},
		{"nothing", "", question + "cancelled\n", []string{"--squash"}, output.Usage, 0},
		{"the method too", "2\ny\n", methods + question, nil, output.OK, 1},
		{"the method, then no", "2\n\n", methods + question + "cancelled\n", nil, output.Usage, 0},
		{"a wrong method", "4\ny\n", methods + "invalid choice \"4\"\nhint: enter a number from 1 to 3\n", nil, output.Usage, 0},
		{"the method only, with --yes", "2\n", methods, []string{"--yes"}, output.OK, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			api := mergeAPI(t, stackOf(5, 6, 7))

			got := run(t, opts{api: api.Server, clock: &fakeClock{}, stdin: tt.stdin, interactive: true}, append([]string{"pr", "merge", "6"}, tt.args...)...)

			if got.code != tt.code || got.stderr != tt.stderr || len(api.Writes()) != tt.writes {
				t.Errorf("got %d, sent %q, stderr\n%s\nwant %d,\n%s", got.code, api.Writes(), got.stderr, tt.code, tt.stderr)
			}
		})
	}
}

// A title or a branch name that someone else chose must not rewrite what the
// person agrees to.
func TestPRMergeKeepsOthersTextOnItsLine(t *testing.T) {
	title := "Fix\x1b[2K\x1b[1A\r\n  #1 Harmless"
	world := func() *mergeWorld {
		w := stackOf(5, 6)
		w.prs[0].title = title
		w.prs[1].head, w.prs[1].fork = "b6\u009b2K", true
		return w
	}
	warning := "warning: branch b6 2K stays on GitHub: it is in a fork\n"
	plan := "Merge into main (squash):\n  #5 Fix [2K [1A    #1 Harmless (b5 at 5555555)\n  #6 Title 6 (b6 2K at 6666666)\nThen delete branch b5 on GitHub.\n"
	args := []string{"pr", "merge", "6", "--squash", "--delete-branch"}

	githubRepo(t)
	got := run(t, opts{api: mergeAPI(t, world()).Server, stdin: "n\n", interactive: true}, args...)
	if want := warning + plan + "This cannot be undone. Continue? [y/N] cancelled\n"; got.code != output.Usage || got.stderr != want {
		t.Errorf("question: got %d %q\nwant %q", got.code, got.stderr, want)
	}

	got = run(t, opts{api: mergeAPI(t, world()).Server}, append(args, "--dry-run")...)
	if got.code != output.OK || got.stderr != warning || !strings.HasPrefix(got.stdout, plan+"PUT ") {
		t.Errorf("dry run: got %d %q %q\nwant %q", got.code, got.stdout, got.stderr, plan)
	}

	// JSON escapes the title, and a program gets it as it is.
	got = run(t, opts{api: mergeAPI(t, world()).Server}, append(args, "--dry-run", "--json")...)
	o := decode[struct{ Summary mergeOutcome }](t, got.stdout)
	if len(o.Summary.PullRequests) != 2 || o.Summary.PullRequests[0].Title != title || strings.Contains(got.stdout, "\x1b") {
		t.Errorf("JSON: got %q", got.stdout)
	}
}

func TestPRMergeDryRun(t *testing.T) {
	body := `{"merge_method":"squash","merge_action":"direct_merge","sha":"` + shaOf(6) + `"}`
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"JSON", []string{"--json"}, `{"operations":[{"method":"PUT","path":"/repos/o/r/pulls/6/merge-async","body":` + body + `},` +
			`{"method":"DELETE","path":"/repos/o/r/git/refs/heads/b5"}],"summary":{"state":"merged","method":"squash","base":"main","pull_requests":[` +
			`{"number":5,"title":"Title 5","url":"https://github.com/o/r/pull/5","branch":"b5","head_sha":"` + shaOf(5) + `"},` +
			`{"number":6,"title":"Title 6","url":"https://github.com/o/r/pull/6","branch":"b6","head_sha":"` + shaOf(6) + `"}],` +
			`"warnings":["branch b6 stays on GitHub: pull request #7 is based on it"]}}` + "\n"},
		{"text", nil, "Merge into main (squash):\n  #5 Title 5 (b5 at 5555555)\n  #6 Title 6 (b6 at 6666666)\nThen delete branch b5 on GitHub.\n" +
			"PUT /repos/o/r/pulls/6/merge-async\n{\n  \"merge_method\": \"squash\",\n  \"merge_action\": \"direct_merge\",\n  \"sha\": \"" + shaOf(6) + "\"\n}\n" +
			"DELETE /repos/o/r/git/refs/heads/b5\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			api := mergeAPI(t, stackOf(5, 6, 7))

			got := run(t, opts{api: api.Server}, append([]string{"pr", "merge", "6", "--squash", "--delete-branch", "--dry-run"}, tt.args...)...)

			if got.code != output.OK || got.stdout != tt.want {
				t.Errorf("got %d\n%s\nwant\n%s", got.code, got.stdout, tt.want)
			}
			if warned := got.stderr == "warning: branch b6 stays on GitHub: pull request #7 is based on it\n"; warned == (tt.name == "JSON") {
				t.Errorf("stderr = %q", got.stderr)
			}
			if len(api.Writes()) != 0 || len(auditLog(t)) != 0 {
				t.Errorf("sent %q, logged %v", api.Writes(), auditLog(t))
			}
		})
	}
}

func TestPRMergeStack(t *testing.T) {
	githubRepo(t)
	w := stackOf(4, 5, 6, 7)
	w.pr(4).state = "MERGED"
	w.polls = []string{asyncRunning, asyncRunning, asyncDone}
	clock := &fakeClock{}
	api := mergeAPI(t, w)

	got := run(t, opts{api: api.Server, clock: clock}, "pr", "merge", "6", "--squash", "--subject", "S", "--body", "B", "--yes", "--json")

	o := decode[mergeOutcome](t, got.stdout)
	if got.code != output.OK || o.State != "merged" || o.SHA != mergeSHA || o.Base != "main" || !slices.Equal(o.numbers(), []int{5, 6}) {
		t.Errorf("got %d %q %+v", got.code, got.stderr, o)
	}
	want := []string{`PUT /repos/o/r/pulls/6/merge-async {"commit_message":"B","commit_title":"S","merge_action":"direct_merge","merge_method":"squash","sha":"` + shaOf(6) + `"}`}
	if !slices.Equal(api.Writes(), want) {
		t.Errorf("sent %q, want %q", api.Writes(), want)
	}
	for _, c := range api.Calls() {
		if strings.Contains(c.Path, "merge-async") && c.Header.Get("X-GitHub-Api-Version") != "2026-03-10" {
			t.Errorf("%s %s sent version %q", c.Method, c.Path, c.Header.Get("X-GitHub-Api-Version"))
		}
	}
	if !slices.Equal(clock.sleeps, []time.Duration{time.Second, time.Second}) {
		t.Errorf("slept %v, want a second between polls", clock.sleeps)
	}
	if log := auditLog(t); len(log) != 1 || log[0]["target"] != "#5 #6" || log[0]["error"] != nil {
		t.Errorf("audit log = %v", log)
	}
}

// After a timeout, the same command joins the merge that is still running.
func TestPRMergeStackTimesOutAndWaitsOn(t *testing.T) {
	githubRepo(t)
	w := stackOf(5, 6)
	w.polls = []string{asyncRunning}

	got, o, _ := prMerge(t, w, "6", "--squash")

	if e := jsonError(t, got.stderr); got.code != output.Timeout || o.State != "pending" || o.SHA != "" || e["kind"] != "timeout" {
		t.Errorf("got %d %+v %v", got.code, o, e)
	}

	w.polls = []string{asyncDone}
	w.put = func(w *mergeWorld, _ restCall) (int, string) {
		return http.StatusConflict, fmt.Sprintf(asyncAccepted, shaOf(6))
	}
	if got, o, _ = prMerge(t, w, "6", "--squash"); got.code != output.OK || o.State != "merged" || o.SHA != mergeSHA {
		t.Errorf("again: got %d %q %+v", got.code, got.stderr, o)
	}
}

func TestPRMergeStackDoesNotJoinAnotherMerge(t *testing.T) {
	for name, args := range map[string][]string{"another method": {"--rebase"}, "another head": {"--squash"}} {
		t.Run(name, func(t *testing.T) {
			githubRepo(t)
			w := stackOf(5, 6)
			w.put = func(*mergeWorld, restCall) (int, string) {
				head := shaOf(6)
				if name == "another head" {
					head = shaOf(8)
				}
				return http.StatusConflict, fmt.Sprintf(asyncAccepted, head)
			}

			got, _, _ := prMerge(t, w, append(args, "6")...)

			if e := jsonError(t, got.stderr); got.code != output.Unmet || e["kind"] != "merge_in_progress" || !strings.Contains(e["message"].(string), "squash") {
				t.Errorf("got %d %v", got.code, e)
			}
		})
	}
}

func requiredCheck(conclusion string) string {
	status := "COMPLETED"
	if conclusion == "" {
		status = "IN_PROGRESS"
	}
	return `{"__typename":"CheckRun","name":"test","status":"` + status + `","conclusion":"` + conclusion + `","isRequired":true}`
}

func TestPRMergeStopsAtWhatIsInTheWay(t *testing.T) {
	tests := []struct {
		name   string
		change func(*worldPR)
		code   output.ExitCode
		kind   string
		says   string
	}{
		{"closed", func(p *worldPR) { p.state = "CLOSED" }, output.Unmet, "closed", "closed"},
		{"a draft", func(p *worldPR) { p.draft = true }, output.Unmet, "draft", "draft"},
		{"a conflict", func(p *worldPR) { p.status = "DIRTY" }, output.Unmet, "conflict", "conflicts"},
		{"behind", func(p *worldPR) { p.status = "BEHIND" }, output.Unmet, "behind", "behind"},
		{"a failed required check", func(p *worldPR) { p.status, p.checks = "BLOCKED", requiredCheck("FAILURE") }, output.CIFailed, "ci_failed", "1 of 1 checks failed"},
		{"a pending required check", func(p *worldPR) { p.status, p.checks = "BLOCKED", requiredCheck("") }, output.Pending, "pending", "still pending"},
		{"no review", func(p *worldPR) { p.status, p.review = "BLOCKED", "REVIEW_REQUIRED" }, output.Unmet, "blocked", "approve"},
		{"requested changes", func(p *worldPR) { p.status, p.review = "BLOCKED", "CHANGES_REQUESTED" }, output.Unmet, "blocked", "changes"},
		{"another rule", func(p *worldPR) { p.status, p.checks = "BLOCKED", requiredCheck("SUCCESS") }, output.Unmet, "blocked", "rule of"},
	}
	for _, tt := range tests {
		for _, stacked := range []bool{false, true} {
			t.Run(fmt.Sprint(tt.name, stacked), func(t *testing.T) {
				githubRepo(t)
				w, blamed := &mergeWorld{prs: []*worldPR{openPR(6)}}, 6
				if stacked {
					w, blamed = stackOf(5, 6), 5
				}
				tt.change(w.pr(blamed))

				got, _, api := prMerge(t, w, "6", "--squash")

				e := jsonError(t, got.stderr)
				message := e["message"].(string)
				if got.code != tt.code || e["kind"] != tt.kind || !strings.Contains(message, tt.says) || !strings.Contains(message, fmt.Sprintf("#%d", blamed)) || e["hint"] == "" {
					t.Errorf("got %d %v", got.code, e)
				}
				if got.stdout != "" || len(api.Writes()) != 0 || len(auditLog(t)) != 0 {
					t.Errorf("stdout %q, sent %q", got.stdout, api.Writes())
				}
			})
		}
	}
}

// As gh does, and GitHub's own button.
func TestPRMergeWarnsOfChecksThatAreNotRequired(t *testing.T) {
	githubRepo(t)
	w := &mergeWorld{prs: []*worldPR{openPR(7, func(p *worldPR) {
		p.status, p.checks = "UNSTABLE", `{"__typename":"CheckRun","name":"lint","status":"COMPLETED","conclusion":"FAILURE"}`
	})}}

	got, o, api := prMerge(t, w, "7", "--squash")

	if got.code != output.OK || o.State != "merged" || len(api.Writes()) != 1 || len(o.Warnings) != 1 || !strings.Contains(o.Warnings[0], "1 fail") {
		t.Errorf("got %d %+v", got.code, o)
	}
	// With --json, stderr is for errors.
	if got.stderr != "" {
		t.Errorf("stderr = %q", got.stderr)
	}
	w.prs[0].state, w.prs[0].status = "OPEN", "UNSTABLE"
	if got := run(t, opts{api: mergeAPI(t, w).Server}, "pr", "merge", "7", "--squash", "--yes"); got.stderr != "warning: "+o.Warnings[0]+"\n" {
		t.Errorf("for a person: stderr = %q", got.stderr)
	}
}

func TestPRMergeWaitsForGitHubToKnowTheState(t *testing.T) {
	tests := []struct {
		name  string
		known int
		code  output.ExitCode
		slept int
	}{
		{"it turns out to conflict", 2, output.Unmet, 2},
		// GitHub decides then.
		{"it never knows", 100, output.OK, 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			w := &mergeWorld{prs: []*worldPR{openPR(7)}, status: func() string {
				if len(clock.sleeps) < tt.known {
					return "UNKNOWN"
				}
				return "DIRTY"
			}}
			api := mergeAPI(t, w)

			got := run(t, opts{api: api.Server, clock: clock}, "pr", "merge", "7", "--squash", "--yes")

			if got.code != tt.code || len(clock.sleeps) != tt.slept {
				t.Errorf("got %d %q after %v", got.code, got.stderr, clock.sleeps)
			}
		})
	}
}

// The messages are GitHub's.
func TestPRMergeWhenGitHubDoesNotMerge(t *testing.T) {
	refuse := func(status int, message string, change func(*mergeWorld)) func(*mergeWorld, restCall) (int, string) {
		return func(w *mergeWorld, _ restCall) (int, string) {
			change(w)
			return status, `{"message":"` + message + `","status":"` + strconv.Itoa(status) + `"}`
		}
	}
	none := func(*mergeWorld) {}
	tests := []struct {
		name string
		put  func(*mergeWorld, restCall) (int, string)
		code output.ExitCode
		kind string
		says string
	}{
		{"a push in between", refuse(409, "Head branch was modified. Review and try the merge again.", none), output.Unmet, "head_moved", "pushed"},
		{"a conflict it had not found yet", refuse(405, "Pull Request has merge conflicts", func(w *mergeWorld) { w.prs[0].status = "DIRTY" }), output.Unmet, "conflict", "#7"},
		{"something else", refuse(405, "Base branch was modified. Review and try the merge again.", none), output.Unmet, "not_mergeable", "Base branch was modified"},
		{"no permission", refuse(403, "Resource not accessible by integration", none), output.Forbidden, "missing_scope", "not accessible"},
		{"a server error", refuse(502, "Server Error", none), output.Unexpected, "unexpected", "502"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)

			got, _, _ := prMerge(t, &mergeWorld{prs: []*worldPR{openPR(7)}, put: tt.put}, "7", "--squash", "--delete-branch")

			e := jsonError(t, got.stderr)
			if got.code != tt.code || e["kind"] != tt.kind || !strings.Contains(e["message"].(string), tt.says) || got.stdout != "" {
				t.Errorf("got %d %v, stdout %q", got.code, e, got.stdout)
			}
			if log := auditLog(t); len(log) != 1 || log[0]["error"] != tt.kind {
				t.Errorf("audit log = %v", log)
			}
		})
	}

	t.Run("the answer got lost", func(t *testing.T) {
		githubRepo(t)
		lost := refuse(502, "Server Error", func(w *mergeWorld) { w.merge(7) })

		got, o, _ := prMerge(t, &mergeWorld{prs: []*worldPR{openPR(7)}, put: lost}, "7", "--squash")

		if got.code != output.OK || o.State != "merged" || o.SHA != mergeSHA {
			t.Errorf("got %d %q %+v", got.code, got.stderr, o)
		}
	})
}

func TestPRMergeStackFails(t *testing.T) {
	const notInLine = "Stack needs to be rebased: PR #6's branch is not a linear descendant of PR #5's branch."
	at400 := func(message string) func(*mergeWorld, restCall) (int, string) {
		return func(*mergeWorld, restCall) (int, string) { return http.StatusBadRequest, asyncFailedWith(message) }
	}
	tests := []struct {
		name  string
		world func(*mergeWorld)
		kind  string
		says  string
	}{
		{"while it ran", func(w *mergeWorld) { w.polls = []string{asyncRunning, asyncFailedWith(notInLine)} }, "merge_failed", notInLine},
		{"at once", func(w *mergeWorld) { w.put = at400("Pull request is locked.") }, "merge_failed", "Pull request is locked."},
		{"a push in between", func(w *mergeWorld) {
			w.put = func(w *mergeWorld, c restCall) (int, string) {
				w.pr(6).sha = shaOf(8)
				return at400("Pull request head branch was modified.")(w, c)
			}
		}, "head_moved", "pushed"},
		// GitHub does not say which one it is.
		{"a draft below since", func(w *mergeWorld) {
			w.put = func(w *mergeWorld, c restCall) (int, string) {
				w.pr(5).draft = true
				return at400("Pull request must be open and not in draft mode in order to be merged.")(w, c)
			}
		}, "draft", "#5"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			w := stackOf(5, 6)
			tt.world(w)

			got, _, api := prMerge(t, w, "6", "--squash", "--delete-branch")

			e := jsonError(t, got.stderr)
			if got.code != output.Unmet || e["kind"] != tt.kind || !strings.Contains(e["message"].(string), tt.says) {
				t.Errorf("got %d %v", got.code, e)
			}
			if len(api.Writes()) != 1 {
				t.Errorf("sent %q, want only the merge", api.Writes())
			}
		})
	}
}

func TestPRMergeOfAMergedPullRequestWritesNothing(t *testing.T) {
	for _, stacked := range []bool{false, true} {
		t.Run(fmt.Sprint(stacked), func(t *testing.T) {
			githubRepo(t)
			w := stackOf(7, 8)
			w.stacked = stacked
			w.pr(7).state = "MERGED"

			// It needs no method either.
			got, o, api := prMerge(t, w, "7")

			if got.code != output.OK || o.State != "merged" || !o.AlreadyMerged || o.SHA != mergeSHA || !slices.Equal(o.numbers(), []int{7}) {
				t.Errorf("got %d %q %+v", got.code, got.stderr, o)
			}
			if len(api.Writes()) != 0 || len(auditLog(t)) != 0 {
				t.Errorf("sent %q", api.Writes())
			}
		})
	}
}

func TestPRMergeAuto(t *testing.T) {
	blocked := func(p *worldPR) { p.status, p.checks = "BLOCKED", requiredCheck("") }
	tests := []struct {
		name     string
		world    *mergeWorld
		args     []string
		code     output.ExitCode
		state    string
		kind     string
		mutation map[string]any
	}{
		{"not mergeable yet", &mergeWorld{prs: []*worldPR{openPR(7, blocked)}}, []string{"--squash", "--subject", "S", "--body", ""}, output.OK, "auto_merge", "",
			map[string]any{"pullRequestId": "PR_7", "expectedHeadOid": shaOf(7), "mergeMethod": "SQUASH", "commitHeadline": "S", "commitBody": ""}},
		{"not allowed", &mergeWorld{prs: []*worldPR{openPR(7, blocked)}, noAutoMerge: true}, []string{"--squash"}, output.Unmet, "", "auto_merge_disabled", nil},
		{"no method", &mergeWorld{prs: []*worldPR{openPR(7, blocked)}}, nil, output.Usage, "", "usage", nil},
		{"closed", &mergeWorld{prs: []*worldPR{openPR(7, func(p *worldPR) { p.state, p.status = "CLOSED", "UNKNOWN" })}}, []string{"--squash"}, output.Unmet, "", "closed", nil},
		{"a stack", func() *mergeWorld { w := stackOf(6, 7); blocked(w.pr(7)); return w }(), []string{"--squash"}, output.Pending, "", "pending", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)

			got, o, api := prMerge(t, tt.world, append(tt.args, "7", "--auto", "--delete-branch")...)

			if got.code != tt.code || o.State != tt.state || len(api.Writes()) != 0 {
				t.Errorf("got %d %q %+v, sent %q", got.code, got.stderr, o, api.Writes())
			}
			if tt.kind != "" && jsonError(t, got.stderr)["kind"] != tt.kind {
				t.Errorf("stderr = %q, want %s", got.stderr, tt.kind)
			}
			var want []map[string]any
			if tt.mutation != nil {
				want = []map[string]any{tt.mutation}
				if len(o.Warnings) != 1 || !strings.Contains(o.Warnings[0], "the branch stays") {
					t.Errorf("warnings = %q", o.Warnings)
				}
			}
			if !reflect.DeepEqual(api.mutations(), want) {
				t.Errorf("mutations = %v, want %v", api.mutations(), want)
			}
		})
	}
}

func TestPRMergeIntoAMergeQueue(t *testing.T) {
	githubRepo(t)
	blocked := func(p *worldPR) { p.status = "BLOCKED" }

	// The queue's own method applies, so none is needed.
	got, o, api := prMerge(t, &mergeWorld{prs: []*worldPR{openPR(7, blocked)}, queue: true}, "7")
	want := []map[string]any{{"pullRequestId": "PR_7", "expectedHeadOid": shaOf(7)}}
	if got.code != output.OK || o.State != "queued" || o.Method != "" || len(o.Warnings) != 0 || len(api.Writes()) != 0 || !reflect.DeepEqual(api.mutations(), want) {
		t.Errorf("got %d %q %+v, mutations %v", got.code, got.stderr, o, api.mutations())
	}

	got, o, _ = prMerge(t, &mergeWorld{prs: []*worldPR{openPR(7, blocked)}, queue: true}, "7", "--squash")
	if got.code != output.OK || len(o.Warnings) != 1 || !strings.Contains(o.Warnings[0], "merge queue") {
		t.Errorf("with a method: got %d %+v", got.code, o)
	}

	got, _, api = prMerge(t, &mergeWorld{prs: []*worldPR{openPR(7, blocked)}, queue: true}, "7", "--delete-branch")
	if got.code != output.Usage || len(api.mutations()) != 0 || len(api.Writes()) != 0 {
		t.Errorf("with --delete-branch: got %d %q", got.code, got.stderr)
	}

	got, o, api = prMerge(t, &mergeWorld{prs: []*worldPR{openPR(7, func(p *worldPR) { p.inQueue = true })}, queue: true}, "7")
	if got.code != output.OK || o.State != "queued" || len(api.mutations()) != 0 {
		t.Errorf("already in it: got %d %+v, mutations %v", got.code, o, api.mutations())
	}

	w := stackOf(6, 7)
	w.queue, w.polls = true, []string{`{"status":"enqueued","details":{"message":"Pull request was added to the merge queue."}}`}
	blocked(w.pr(7))
	got, o, api = prMerge(t, w, "7")
	if want := []string{`PUT /repos/o/r/pulls/7/merge-async {"merge_action":"merge_queue","sha":"` + shaOf(7) + `"}`}; got.code != output.OK ||
		o.State != "queued" || !slices.Equal(o.numbers(), []int{6, 7}) || !slices.Equal(api.Writes(), want) {
		t.Errorf("a stack: got %d %q %+v, sent %q", got.code, got.stderr, o, api.Writes())
	}
}

func TestPRMergeDeletesTheBranchOnGitHub(t *testing.T) {
	const put, del = "PUT /repos/o/r/pulls/7/merge ", "DELETE /repos/o/r/git/refs/heads/"
	tests := []struct {
		name  string
		world func(*mergeWorld)
		// deletes is the branch that is deleted, and says the warning otherwise.
		deletes, says string
	}{
		{"its only use", func(*mergeWorld) {}, "b7", ""},
		{"with a name to escape", func(w *mergeWorld) { w.prs[0].head = "fix/a#1 %" }, "fix/a#1 %", ""},
		{"the default branch", func(w *mergeWorld) { w.prs[0].head, w.prs[0].base = "main", "release" }, "", "default branch"},
		{"of a fork", func(w *mergeWorld) { w.prs[0].fork = true }, "", "fork"},
		{"another is based on it", func(w *mergeWorld) { w.prs = append(w.prs, openPR(8, func(p *worldPR) { p.base = "b7" })) }, "", "#8 is based on it"},
		{"another is open from it", func(w *mergeWorld) { w.prs = append(w.prs, openPR(8, func(p *worldPR) { p.head = "b7" })) }, "", "#8 is open from it"},
		{"a fork has a branch of that name", func(w *mergeWorld) {
			w.prs = append(w.prs, openPR(8, func(p *worldPR) { p.head, p.fork = "b7", true }))
		}, "b7", ""},
		{"a later commit", func(w *mergeWorld) { w.branches = map[string]string{"b7": shaOf(8)} }, "", "did not merge"},
		{"a commit pushed while it merged", func(w *mergeWorld) {
			w.put = func(w *mergeWorld, _ restCall) (int, string) {
				w.merge(7)
				w.branches["b7"] = shaOf(8)
				return http.StatusOK, `{"sha":"` + mergeSHA + `","merged":true}`
			}
		}, "", "did not merge"},
		{"GitHub refuses", func(w *mergeWorld) {
			w.del = func(*mergeWorld, string) (int, string) { return 422, `{"message":"Cannot delete this branch"}` }
		}, "", "Cannot delete this branch"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			w := &mergeWorld{prs: []*worldPR{openPR(7)}}
			tt.world(w)

			got, o, api := prMerge(t, w, "7", "--merge", "--delete-branch")

			if got.code != output.OK || o.State != "merged" || !strings.HasPrefix(api.Writes()[0], put) {
				t.Fatalf("got %d %q %+v, sent %q", got.code, got.stderr, o, api.Writes())
			}
			if tt.says != "" {
				if len(o.Deleted) != 0 || len(o.Warnings) != 1 || !strings.Contains(o.Warnings[0], tt.says) {
					t.Errorf("got %+v", o)
				}
				return
			}
			if !reflect.DeepEqual(o.Deleted, []deletedJSON{{tt.deletes, true, false}}) || len(o.Warnings) != 0 || !slices.Equal(api.Writes()[1:], []string{del + tt.deletes}) {
				t.Errorf("got %+v, sent %q", o, api.Writes())
			}
		})
	}
}

// Such as with the repository setting that deletes merged branches.
func TestPRMergeTakesABranchThatIsGoneAsDeleted(t *testing.T) {
	gone := func(w *mergeWorld, _ restCall) (int, string) {
		w.merge(7)
		w.branches["b7"] = ""
		return http.StatusOK, `{"sha":"` + mergeSHA + `","merged":true}`
	}
	for _, late := range []bool{false, true} {
		t.Run(fmt.Sprint(late), func(t *testing.T) {
			githubRepo(t)
			w := &mergeWorld{prs: []*worldPR{openPR(7)}}
			if late {
				w.del = func(w *mergeWorld, name string) (int, string) {
					w.branches[name] = ""
					return 422, `{"message":"Reference does not exist"}`
				}
			} else {
				w.put = gone
			}

			if got, o, _ := prMerge(t, w, "7", "--merge", "--delete-branch"); got.code != output.OK || len(o.Warnings) != 0 || len(o.Deleted) != 1 || !o.Deleted[0].Remote {
				t.Errorf("got %d %+v", got.code, o)
			}
		})
	}
}

// A run that stopped between the merge and the deletion can be repeated.
func TestPRMergeDeletesTheBranchOfAMergedPullRequest(t *testing.T) {
	githubRepo(t)
	w := &mergeWorld{prs: []*worldPR{openPR(7, func(p *worldPR) { p.state = "MERGED" })}}

	got, o, api := prMerge(t, w, "7", "--squash", "--delete-branch")

	if got.code != output.OK || !o.AlreadyMerged || !slices.Equal(api.Writes(), []string{"DELETE /repos/o/r/git/refs/heads/b7"}) {
		t.Errorf("got %d %+v, sent %q", got.code, o, api.Writes())
	}

	w.branches = nil
	got = run(t, opts{api: mergeAPI(t, w).Server, stdin: "n\n", interactive: true}, "pr", "merge", "7", "--delete-branch")
	want := "Pull request #7 is merged already.\nThen delete branch b7 on GitHub.\nThis cannot be undone. Continue? [y/N] cancelled\n"
	if got.code != output.Usage || got.stderr != want {
		t.Errorf("question: got %d %q, want %q", got.code, got.stderr, want)
	}
}

func TestPRMergeStackDeletesWhatNothingNeeds(t *testing.T) {
	githubRepo(t)

	got, o, _ := prMerge(t, stackOf(5, 6, 7), "6", "--squash", "--delete-branch")

	if got.code != output.OK || !reflect.DeepEqual(o.Deleted, []deletedJSON{{"b5", true, false}}) || len(o.Warnings) != 1 || !strings.Contains(o.Warnings[0], "#7 is based on it") {
		t.Errorf("got %d %+v", got.code, o)
	}
}

// localWorld is a git repository on main with a branch b7 that has one more
// commit, and pull request 7 for it. No git command in it reaches the network.
func localWorld(t *testing.T) *mergeWorld {
	t.Helper()
	githubRepo(t, []string{"config", "protocol.allow", "never"}, []string{"checkout", "-q", "-b", "main"}, commitArgs("base"),
		[]string{"checkout", "-q", "-b", "b7"}, commitArgs("seven"), []string{"checkout", "-q", "main"})
	return &mergeWorld{prs: []*worldPR{openPR(7, func(p *worldPR) { p.sha = gitOut(t, "rev-parse", "b7") })}}
}

func TestPRMergeDeletesTheLocalBranch(t *testing.T) {
	tests := []struct {
		name string
		git  [][]string
		args []string
		// on is the branch checked out afterwards, and says the warning when
		// b7 stays.
		on, says string
	}{
		{"at the merged commit", nil, nil, "main", ""},
		{"behind the merged commit", [][]string{{"branch", "-f", "b7", "main"}}, nil, "main", ""},
		{"checked out", [][]string{{"checkout", "-q", "b7"}}, nil, "main", ""},
		{"a commit that is not pushed", [][]string{{"checkout", "-q", "b7"}, commitArgs("later"), {"checkout", "-q", "main"}}, nil, "main", "may have commits"},
		{"a commit that is not pushed, checked out", [][]string{{"checkout", "-q", "b7"}, commitArgs("later")}, nil, "b7", "may have commits"},
		{"checked out in another worktree", [][]string{{"worktree", "add", "-q", "../other", "b7"}}, nil, "main", "other"},
		{"checked out, and main in another worktree", [][]string{{"checkout", "-q", "b7"}, {"worktree", "add", "-q", "../other", "main"}}, nil, "b7", "checked out"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := localWorld(t)
			for _, args := range tt.git {
				gitOut(t, args...)
			}

			got, o, _ := prMerge(t, w, "7", "--squash", "--delete-branch")

			if got.code != output.OK || o.State != "merged" || len(o.Deleted) != 1 || !o.Deleted[0].Remote || o.Deleted[0].Local != (tt.says == "") {
				t.Errorf("got %d %+v", got.code, o)
			}
			if stays := hasBranch("b7"); stays != (tt.says != "") || !strings.Contains(strings.Join(o.Warnings, "\n"), tt.says) {
				t.Errorf("b7 stays: %t, warnings %q", stays, o.Warnings)
			}
			if on := gitOut(t, "branch", "--show-current"); on != tt.on {
				t.Errorf("on %s, want %s", on, tt.on)
			}
		})
	}
}

func TestPRMergeLeavesOtherLocalBranchesAlone(t *testing.T) {
	t.Run("with -R", func(t *testing.T) {
		w := localWorld(t)
		got, o, _ := prMerge(t, w, "7", "--squash", "--delete-branch", "-R", "o/r")
		if got.code != output.OK || !reflect.DeepEqual(o.Deleted, []deletedJSON{{"b7", true, false}}) || !hasBranch("b7") {
			t.Errorf("got %d %+v, branches %v", got.code, o, localBranches(t))
		}
	})
	// A fork's main has every commit of the local one.
	t.Run("the main of a fork", func(t *testing.T) {
		w := localWorld(t)
		w.prs[0].head, w.prs[0].fork = "main", true
		got, o, _ := prMerge(t, w, "7", "--squash", "--delete-branch")
		if got.code != output.OK || len(o.Deleted) != 0 || !hasBranch("main") {
			t.Errorf("got %d %+v, branches %v", got.code, o, localBranches(t))
		}
	})
	t.Run("with --dry-run", func(t *testing.T) {
		w := localWorld(t)
		gitOut(t, "checkout", "-q", "b7")
		api := mergeAPI(t, w)
		got := run(t, opts{api: api.Server}, "pr", "merge", "7", "--squash", "--delete-branch", "--dry-run")
		plan := "\nDELETE /repos/o/r/git/refs/heads/b7\ngit checkout --quiet main --\n" +
			"git pull --quiet --ff-only origin refs/heads/main\ngit branch -D -- b7\n"
		if got.code != output.OK || !strings.HasSuffix(got.stdout, plan) || gitOut(t, "branch", "--show-current") != "b7" || len(api.Writes()) != 0 {
			t.Errorf("got %d %q\n%s", got.code, got.stderr, got.stdout)
		}
	})
}

func TestPRMergeOfTheCurrentBranchWarnsOfCommitsThatAreNotPushed(t *testing.T) {
	for _, pushed := range []bool{true, false} {
		t.Run(fmt.Sprint(pushed), func(t *testing.T) {
			w := localWorld(t)
			gitOut(t, "checkout", "-q", "b7")
			if !pushed {
				gitOut(t, commitArgs("later")...)
			}

			got, o, _ := prMerge(t, w, "--squash")

			want := 1
			if pushed {
				want = 0
			}
			if got.code != output.OK || o.Number != 7 || len(o.Warnings) != want {
				t.Errorf("got %d %+v", got.code, o)
			}
		})
	}
}

func TestPRMergeTakesTheFlagsOfGh(t *testing.T) {
	got := run(t, opts{}, "pr", "merge", "--help")
	for _, flag := range []string{"--merge", "--squash", "--rebase", "--delete-branch", "--auto", "--subject", "--body", "--yes", "--dry-run", "--json"} {
		if !strings.Contains(got.stdout, flag) {
			t.Errorf("help lacks %s", flag)
		}
	}
}
