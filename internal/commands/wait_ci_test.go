package commands_test

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mattn/go-runewidth"

	"github.com/kosuke9809/ghm/internal/output"
)

// fakeClock passes only while something sleeps on it.
type fakeClock struct {
	mu     sync.Mutex
	passed time.Duration
	sleeps []time.Duration
	// since is set for a clock that runs by itself, ptySpeed times as fast as a
	// real one.
	since time.Time
	// runs starts such a clock when it is first read, so that a ghm that is slow
	// to start does not find that its CI has moved on.
	runs bool
}

func (c *fakeClock) Now() time.Time {
	return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(c.elapsed())
}

func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.since.IsZero() {
		select {
		case <-time.After(d / ptySpeed):
		case <-ctx.Done():
		}
		return ctx.Err()
	}
	c.passed += d
	c.sleeps = append(c.sleeps, d)
	return ctx.Err()
}

func (c *fakeClock) elapsed() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.runs && c.since.IsZero() {
		c.since = time.Now()
	}
	if !c.since.IsZero() {
		return time.Since(c.since) * ptySpeed
	}
	return c.passed
}

type workflowRun struct {
	suite               int
	name, event, status string
	path                string
	// workflow is the workflow's name when the run's own name is another.
	workflow string
}

type checkRunOf struct {
	id, suite                           int
	name, status, conclusion, startedAt string
	completedAt                         string
	required                            bool
}

type commitCI struct {
	runs     []workflowRun
	checks   []checkRunOf
	statuses []string
}

// ciWorld is what GitHub knows about pull request 7 of o/r, from o/r's
// feat/x into main.
type ciWorld struct {
	head, mergeable string
	// pushed is the branch's commit when the pull request does not show it yet.
	pushed string
	// updated is when head last changed, on the test's clock.
	updated time.Duration
	// more is further members of the pull request's JSON, each after a comma.
	more string
	// skew is how far GitHub's clock is ahead of the local one.
	skew    time.Duration
	commits map[string]commitCI
	review  reviewWorld
	// broken answers requests to the REST API in place of GitHub, those whose
	// path ends in brokenPath.
	broken     http.HandlerFunc
	brokenPath string
}

type change struct {
	at    time.Duration
	apply func(*ciWorld)
}

type waitServer struct {
	*httptest.Server
	mu    sync.Mutex
	calls []string
}

// waitAPI serves a ciWorld that goes through changes as clock passes them. It
// answers REST requests with an ETag, and with 304 while nothing changed, as
// GitHub does, and records each as "STATUS PATH", or as "graphql".
func waitAPI(t *testing.T, clock *fakeClock, changes ...change) *waitServer {
	t.Helper()
	s := &waitServer{}
	world := &ciWorld{mergeable: "unstable", commits: map[string]commitCI{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		for len(changes) > 0 && changes[0].at <= clock.elapsed() {
			head := world.head
			changes[0].apply(world)
			if world.head != head {
				world.updated = changes[0].at
			}
			changes = changes[1:]
		}
		if r.URL.Path == "/graphql" {
			s.calls = append(s.calls, "graphql")
			var call gqlCall
			_ = json.NewDecoder(r.Body).Decode(&call)
			fmt.Fprint(w, world.graphQL(call))
			return
		}
		if world.broken != nil && strings.HasSuffix(r.URL.Path, world.brokenPath) {
			s.calls = append(s.calls, "broken "+r.URL.Path)
			world.broken(w, r)
			return
		}
		body, ok := world.rest(r, clock)
		if !ok {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		sum := fnv.New64()
		fmt.Fprint(sum, r.URL, body)
		etag := fmt.Sprintf(`W/"%x"`, sum.Sum64())
		status := http.StatusOK
		if r.Header.Get("If-None-Match") == etag {
			status = http.StatusNotModified
		}
		s.calls = append(s.calls, fmt.Sprintf("%d %s", status, r.URL.Path))
		w.Header().Set("ETag", etag)
		w.Header().Set("Date", clock.Now().Add(world.skew).Format(http.TimeFormat))
		w.WriteHeader(status)
		if status == http.StatusOK {
			fmt.Fprint(w, body)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *waitServer) Calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

func (s *waitServer) count(call string) int {
	n := 0
	for _, c := range s.Calls() {
		if c == call {
			n++
		}
	}
	return n
}

func (g *ciWorld) rest(r *http.Request, clock *fakeClock) (string, bool) {
	if body, ok := g.review.rest(r); ok {
		return body, true
	}
	q := r.URL.Query()
	switch path := strings.TrimPrefix(r.URL.Path, "/repos/o/r"); {
	case path == "/pulls/7":
		return fmt.Sprintf(`{"number":7,"mergeable_state":%q,"updated_at":%q,"base":{"ref":"main"},"head":{"ref":"feat/x","sha":%q,"repo":{"full_name":"o/r"}},%s%s}`,
			g.mergeable, clock.Now().Add(g.skew+g.updated-clock.elapsed()).Format(time.RFC3339), g.head, g.review.requests(), g.more), true
	case path == "/git/ref/heads/feat/x":
		return fmt.Sprintf(`{"object":{"sha":%q}}`, cmp.Or(g.pushed, g.head)), true
	case path == "/actions/runs":
		var runs []string
		for _, run := range g.commits[q.Get("head_sha")].runs {
			runs = append(runs, fmt.Sprintf(`{"name":%q,"event":%q,"status":%q,"check_suite_id":%d,"path":%q,"workflow_id":%d}`, run.name, run.event, run.status, run.suite, run.path, 100+run.suite))
		}
		return restPage("workflow_runs", runs, r), true
	case strings.HasPrefix(path, "/actions/workflows/"):
		for _, run := range g.commits[g.head].runs {
			if path == fmt.Sprintf("/actions/workflows/%d", 100+run.suite) {
				return fmt.Sprintf(`{"name":%q}`, cmp.Or(run.workflow, run.name)), true
			}
		}
	case strings.HasSuffix(path, "/check-runs"):
		var checks []string
		for _, c := range g.commits[commitIn(path)].checks {
			checks = append(checks, fmt.Sprintf(`{"id":%d,"name":%q,"status":%q,"conclusion":%s,"started_at":%q,"completed_at":%s,"details_url":"https://ci.example/%s","check_suite":{"id":%d}}`,
				c.id, c.name, c.status, nullable(c.conclusion), c.startedAt, nullable(c.completedAt), c.name, c.suite))
		}
		return restPage("check_runs", checks, r), true
	case strings.HasSuffix(path, "/status"):
		return restPage("statuses", g.commits[commitIn(path)].statuses, r), true
	}
	return "", false
}

func commitIn(path string) string { return strings.Split(path, "/")[2] }

func nullable(s string) string {
	if s == "" {
		return "null"
	}
	return strconv.Quote(s)
}

// restPage is the page of items that r asks for, in an object like those of
// the endpoints wait reads. The combined status says pending with no statuses.
func restPage(key string, items []string, r *http.Request) string {
	per, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	from := min(max(page-1, 0)*per, len(items))
	return fmt.Sprintf(`{"state":"pending","total_count":%d,%q:[%s]}`, len(items), key, strings.Join(items[from:min(from+per, len(items))], ","))
}

func (g *ciWorld) graphQL(c gqlCall) string {
	if strings.Contains(c.Query, "pullRequests(headRefName:") {
		return data(`{"repository":{"pullRequests":{"nodes":[{"number":7,"state":"OPEN"}]}}}`)
	}
	ci := g.commits[g.head]
	var contexts []string
	for _, check := range ci.checks {
		run := workflowRun{}
		for _, r := range ci.runs {
			if r.suite == check.suite {
				run = r
			}
		}
		contexts = append(contexts, fmt.Sprintf(`{"__typename":"CheckRun","name":%q,"checkSuite":{"workflowRun":{"event":%q,"workflow":{"name":%q}}},"isRequired":%t}`,
			check.name, run.event, cmp.Or(run.workflow, run.name), check.required))
	}
	return data(`{"repository":{"pullRequest":{"commits":{"nodes":[{"commit":{"statusCheckRollup":{"contexts":` + page(contexts, c.Variables) + `}}}]}}}}`)
}

const (
	oldSHA = "1111111111111111111111111111111111111111"
	newSHA = "2222222222222222222222222222222222222222"
)

func headIs(sha string) func(*ciWorld) { return func(g *ciWorld) { g.head = sha } }

// ci sets sha's CI to one workflow run, in the given status, with checks.
func ci(sha, runStatus string, checks ...checkRunOf) func(*ciWorld) {
	return func(g *ciWorld) {
		for i := range checks {
			checks[i].suite = 1
		}
		g.commits[sha] = commitCI{runs: []workflowRun{{suite: 1, name: "CI", event: "pull_request", status: runStatus}}, checks: checks}
	}
}

func both(changes ...func(*ciWorld)) func(*ciWorld) {
	return func(g *ciWorld) {
		for _, c := range changes {
			c(g)
		}
	}
}

func check(name, status, conclusion string) checkRunOf {
	return checkRunOf{name: name, status: status, conclusion: conclusion, startedAt: "2026-01-01T00:00:00Z"}
}

func (c checkRunOf) asRequired() checkRunOf {
	c.required = true
	return c
}

type waitedCI struct {
	Number         int
	State          string
	HeadSHA        string `json:"head_sha"`
	NoChecks       bool   `json:"no_checks"`
	ElapsedSeconds int    `json:"elapsed_seconds"`
	Checks         []checkRowJSON
}

// buckets are the names and buckets of the checks, sorted.
func (w waitedCI) buckets() string {
	var s []string
	for _, c := range w.Checks {
		s = append(s, c.Name+"="+c.Bucket)
	}
	slices.Sort(s)
	return strings.Join(s, " ")
}

func waitCI(t *testing.T, clock *fakeClock, api *waitServer, args ...string) (result, waitedCI) {
	t.Helper()
	got := run(t, opts{api: api.Server, clock: clock}, append([]string{"wait", "ci", "--json"}, args...)...)
	if got.stdout == "" {
		return got, waitedCI{}
	}
	return got, decode[waitedCI](t, got.stdout)
}

func TestWaitCIPassesOnceEveryCheckPassed(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock,
		change{0, headIs(newSHA)},
		change{5 * time.Second, ci(newSHA, "queued", check("test", "queued", ""))},
		change{40 * time.Second, ci(newSHA, "completed", check("test", "completed", "success"), check("docs", "completed", "skipped"))},
	)

	got, w := waitCI(t, clock, api, "7", "--timeout", "10m")

	want := waitedCI{Number: 7, State: "passed", HeadSHA: newSHA, ElapsedSeconds: 60, Checks: []checkRowJSON{{"test", "SUCCESS", "pass"}, {"docs", "SKIPPED", "skipping"}}}
	if got.code != output.OK || got.stderr != "" || !reflect.DeepEqual(w, want) {
		t.Errorf("got %d %q\n%+v, want\n%+v", got.code, got.stderr, w, want)
	}
}

func TestWaitCICheckRowsHaveTheShapeOfCIStatus(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, change{0, both(headIs(newSHA), ci(newSHA, "completed", check("test", "completed", "success")), func(g *ciWorld) {
		c := g.commits[newSHA]
		c.statuses = []string{`{"context":"cla","state":"success","target_url":"https://status.example/cla","description":"from cla","created_at":"2026-01-01T00:05:00Z"}`}
		g.commits[newSHA] = c
	})})

	got := run(t, opts{api: api.Server, clock: clock}, "wait", "ci", "7", "--timeout", "1m", "--json", "checks")

	want := map[string]any{"checks": []any{
		map[string]any{"name": "test", "state": "SUCCESS", "bucket": "pass", "link": "https://ci.example/test", "workflow": "CI",
			"description": "", "startedAt": "2026-01-01T00:00:00Z", "completedAt": "0001-01-01T00:00:00Z", "event": "pull_request"},
		map[string]any{"name": "cla", "state": "SUCCESS", "bucket": "pass", "link": "https://status.example/cla", "workflow": "",
			"description": "from cla", "startedAt": "0001-01-01T00:00:00Z", "completedAt": "0001-01-01T00:00:00Z", "event": ""},
	}}
	if o := decode[map[string]any](t, got.stdout); got.code != output.OK || !reflect.DeepEqual(o, want) {
		t.Errorf("got %d\n%v, want\n%v", got.code, o, want)
	}
}

func TestWaitCIFailsAsSoonAsOneCheckFails(t *testing.T) {
	for _, conclusion := range []string{"failure", "cancelled"} {
		t.Run(conclusion, func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock,
				change{0, both(headIs(newSHA), ci(newSHA, "in_progress", check("test", "in_progress", ""), check("lint", "in_progress", "")))},
				change{10 * time.Second, ci(newSHA, "in_progress", check("test", "in_progress", ""), check("lint", "completed", conclusion))},
			)

			got, w := waitCI(t, clock, api, "7", "--timeout", "10m")

			if got.code != output.CIFailed || w.State != "failed" || w.ElapsedSeconds != 10 || !strings.Contains(w.buckets(), "test=pending") {
				t.Errorf("got %d %+v", got.code, w)
			}
			if e := jsonError(t, got.stderr); e["kind"] != "ci_failed" || e["message"] != "1 of 2 checks failed" {
				t.Errorf("error = %v", e)
			}
		})
	}
}

func TestWaitCIReadsStatusesToo(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, change{0, both(headIs(newSHA), ci(newSHA, "completed", check("test", "completed", "success")), func(g *ciWorld) {
		c := g.commits[newSHA]
		c.statuses = []string{`{"context":"cla","state":"error"}`}
		g.commits[newSHA] = c
	})})

	if got, w := waitCI(t, clock, api, "7", "--timeout", "1m"); got.code != output.CIFailed || w.buckets() != "cla=fail test=pass" {
		t.Errorf("got %d %s", got.code, w.buckets())
	}
}

func TestWaitCITimesOutAfterALastLook(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, change{0, both(headIs(newSHA), ci(newSHA, "in_progress", check("test", "in_progress", "")))})

	got, w := waitCI(t, clock, api, "7", "--timeout", "45s")

	if got.code != output.Timeout || w.State != "pending" || w.buckets() != "test=pending" || w.ElapsedSeconds != 45 {
		t.Errorf("got %d %+v", got.code, w)
	}
	if want := []time.Duration{10 * time.Second, 20 * time.Second, 15 * time.Second}; !reflect.DeepEqual(clock.sleeps, want) {
		t.Errorf("slept %v, want %v", clock.sleeps, want)
	}
	if e := jsonError(t, got.stderr); e["kind"] != "timeout" || e["code"] != 124.0 || !strings.Contains(e["hint"].(string), "same command again") {
		t.Errorf("error = %v", e)
	}
	// Four looks, and only the first one counts against the rate limit.
	for _, path := range []string{"/repos/o/r/pulls/7", "/repos/o/r/commits/" + newSHA + "/check-runs", "/repos/o/r/commits/" + newSHA + "/status", "/repos/o/r/actions/runs"} {
		if fresh, free := api.count("200 "+path), api.count("304 "+path); fresh != 1 || free != 3 {
			t.Errorf("%s: %d answers of 200 and %d of 304, want 1 and 3", path, fresh, free)
		}
	}
}

func TestWaitCIIntervalsGrowToAMinute(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, change{0, both(headIs(newSHA), ci(newSHA, "in_progress", check("test", "in_progress", "")))})

	waitCI(t, clock, api, "7", "--timeout", "5m")

	s := time.Second
	if want := []time.Duration{10 * s, 20 * s, 30 * s, 40 * s, 50 * s, 60 * s, 60 * s, 30 * s}; !reflect.DeepEqual(clock.sleeps, want) {
		t.Errorf("slept %v, want %v", clock.sleeps, want)
	}
}

func TestWaitCIWithoutChecksSucceedsAfterTheGrace(t *testing.T) {
	tests := []struct {
		args    []string
		elapsed int
	}{
		{nil, 30},
		{[]string{"--grace", "5s"}, 5},
		{[]string{"--grace", "0"}, 0},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.args), func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock, change{0, headIs(newSHA)})

			got, w := waitCI(t, clock, api, append([]string{"7", "--timeout", "10m"}, tt.args...)...)

			want := waitedCI{Number: 7, State: "none", HeadSHA: newSHA, NoChecks: true, ElapsedSeconds: tt.elapsed, Checks: []checkRowJSON{}}
			if got.code != output.OK || got.stderr != "" || !reflect.DeepEqual(w, want) {
				t.Errorf("got %d %q %+v, want %+v", got.code, got.stderr, w, want)
			}
		})
	}
}

func TestWaitCIConflictIsUnmet(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock,
		change{0, func(g *ciWorld) { g.head, g.mergeable = newSHA, "unknown" }},
		change{10 * time.Second, func(g *ciWorld) { g.mergeable = "dirty" }},
	)

	got, w := waitCI(t, clock, api, "7", "--timeout", "10m")

	if got.code != output.Unmet || w.State != "conflict" || w.NoChecks || w.ElapsedSeconds != 10 {
		t.Errorf("got %d %+v", got.code, w)
	}
	if e := jsonError(t, got.stderr); e["kind"] != "conflict" || !strings.Contains(e["message"].(string), "main") {
		t.Errorf("error = %v", e)
	}
}

// pushedRepo is a repository on feat/x whose push to origin git recorded as
// the commit it returns.
func pushedRepo(t *testing.T) (sha string) {
	t.Helper()
	githubRepo(t, []string{"checkout", "-q", "-b", "feat/x"}, commitArgs("one"),
		[]string{"update-ref", "refs/remotes/origin/feat/x", "HEAD"},
		[]string{"config", "branch.feat/x.remote", "origin"}, []string{"config", "branch.feat/x.merge", "refs/heads/feat/x"})
	return gitOut(t, "rev-parse", "HEAD")
}

func TestWaitCIAfterAPushWaitsForTheNewHead(t *testing.T) {
	for _, args := range [][]string{nil, {"feat/x"}, {"7"}, {"https://github.com/o/r/pull/7"}} {
		t.Run(fmt.Sprint(args), func(t *testing.T) {
			pushed := pushedRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock,
				change{0, both(headIs(oldSHA), ci(oldSHA, "completed", check("test", "completed", "failure")))},
				change{time.Second, both(headIs(pushed), ci(pushed, "in_progress", check("test", "in_progress", "")))},
				change{20 * time.Second, ci(pushed, "completed", check("test", "completed", "success"))},
			)

			got, w := waitCI(t, clock, api, append(args, "--timeout", "10m")...)

			if got.code != output.OK || w.State != "passed" || w.HeadSHA != pushed {
				t.Errorf("got %d %q %+v", got.code, got.stderr, w)
			}
		})
	}
}

func TestWaitCIFollowsGitHubWhenSomeoneElsePushedLater(t *testing.T) {
	pushedRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, change{0, both(headIs(newSHA), ci(newSHA, "completed", check("test", "completed", "success")))})

	got, w := waitCI(t, clock, api, "--timeout", "10m")

	if got.code != output.OK || w.HeadSHA != newSHA || w.ElapsedSeconds != 30 {
		t.Errorf("got %d %q %+v", got.code, got.stderr, w)
	}
}

func TestWaitCIFollowsALaterPushOnceItsOwnHeadWasSeen(t *testing.T) {
	pushed := pushedRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock,
		change{0, both(headIs(pushed), ci(pushed, "in_progress", check("test", "in_progress", "")))},
		change{10 * time.Second, both(headIs(newSHA), ci(newSHA, "completed", check("test", "completed", "success")))},
	)

	got, w := waitCI(t, clock, api, "--timeout", "10m")

	if got.code != output.OK || w.HeadSHA != newSHA || w.ElapsedSeconds != 40 {
		t.Errorf("got %d %q %+v", got.code, got.stderr, w)
	}
}

func TestWaitCIDoesNotHoldAnotherBranchToTheCurrentOne(t *testing.T) {
	githubRepo(t, []string{"checkout", "-q", "-b", "other"}, commitArgs("one"), []string{"update-ref", "refs/remotes/origin/other", "HEAD"})
	clock := &fakeClock{}
	api := waitAPI(t, clock, change{-time.Hour, both(headIs(newSHA), ci(newSHA, "completed", check("test", "completed", "success")))})

	if got, w := waitCI(t, clock, api, "7", "--timeout", "10m"); got.code != output.OK || w.ElapsedSeconds != 0 {
		t.Errorf("got %d %q %+v", got.code, got.stderr, w)
	}
}

// Only the branch itself tells of a push from another checkout.
func TestWaitCIAfterAPushFromElsewhereWaitsForTheNewHead(t *testing.T) {
	passed, none := ci(oldSHA, "completed", check("test", "completed", "success").asRequired()), func(*ciWorld) {}
	tests := []struct {
		name  string
		atOld func(*ciWorld)
		args  []string
	}{
		{"passed", passed, nil},
		{"passed, required", passed, []string{"--required"}},
		{"passed, no grace", passed, []string{"--grace", "0"}},
		{"no checks, no grace", none, []string{"--grace", "0"}},
		{"failed", ci(oldSHA, "completed", check("test", "completed", "failure")), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock,
				change{-time.Hour, both(headIs(oldSHA), tt.atOld)},
				change{0, func(g *ciWorld) { g.pushed = newSHA }},
				change{time.Second, both(headIs(newSHA), ci(newSHA, "in_progress", check("test", "in_progress", "").asRequired()))},
				change{50 * time.Second, ci(newSHA, "completed", check("test", "completed", "failure").asRequired())},
			)

			got, w := waitCI(t, clock, api, append([]string{"7", "--timeout", "10m"}, tt.args...)...)

			if got.code != output.CIFailed || w.State != "failed" || w.NoChecks || w.HeadSHA != newSHA {
				t.Errorf("got %d %q %+v", got.code, got.stderr, w)
			}
		})
	}
}

// Right after a push or a new pull request, the checks of one workflow can
// have passed before those of another appear.
func TestWaitCIDoesNotTrustAPassBeforeEveryCheckHadTimeToAppear(t *testing.T) {
	for _, args := range [][]string{nil, {"--required"}} {
		t.Run(fmt.Sprint(args), func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			fast := check("fast", "completed", "success").asRequired()
			api := waitAPI(t, clock,
				change{0, both(headIs(newSHA), ci(newSHA, "completed", fast))},
				change{6 * time.Second, ci(newSHA, "in_progress", fast, check("slow", "in_progress", "").asRequired())},
				change{50 * time.Second, ci(newSHA, "completed", fast, check("slow", "completed", "failure").asRequired())},
			)

			if got, w := waitCI(t, clock, api, append([]string{"7", "--timeout", "10m"}, args...)...); got.code != output.CIFailed || w.State != "failed" {
				t.Errorf("got %d %q %+v", got.code, got.stderr, w)
			}
		})
	}
}

func TestWaitCITrustsAPassOnceTheGraceHasGoneBy(t *testing.T) {
	passed := both(headIs(newSHA), ci(newSHA, "completed", check("test", "completed", "success")))
	tests := []struct {
		name    string
		world   change
		args    []string
		elapsed int
	}{
		{"just pushed", change{0, passed}, nil, 30},
		{"pushed 20 seconds ago", change{-20 * time.Second, passed}, nil, 10},
		{"pushed long ago", change{-time.Hour, passed}, nil, 0},
		{"just pushed, shorter grace", change{0, passed}, []string{"--grace", "5s"}, 5},
		{"just pushed, no grace", change{0, passed}, []string{"--grace", "0"}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}

			got, w := waitCI(t, clock, waitAPI(t, clock, tt.world), append([]string{"7", "--timeout", "10m"}, tt.args...)...)

			if got.code != output.OK || w.State != "passed" || w.NoChecks || w.ElapsedSeconds != tt.elapsed {
				t.Errorf("got %d %q %+v, want 0 after %d seconds", got.code, got.stderr, w, tt.elapsed)
			}
		})
	}
}

func TestWaitCIFailureAndConflictNeedNoGrace(t *testing.T) {
	tests := []struct {
		name  string
		world func(*ciWorld)
		code  output.ExitCode
	}{
		{"failure", ci(newSHA, "completed", check("test", "completed", "failure")), output.CIFailed},
		{"conflict", mergeable("dirty"), output.Unmet},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock, change{0, both(headIs(newSHA), tt.world)})

			if got, w := waitCI(t, clock, api, "7", "--timeout", "10m"); got.code != tt.code || w.ElapsedSeconds != 0 {
				t.Errorf("got %d %+v, want %d at once", got.code, w, tt.code)
			}
		})
	}
}

// Whoever reads only stdout must not take a pass for settled too early.
func TestWaitCITimesOutPendingBeforeAPassIsTrusted(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, change{0, both(headIs(newSHA), ci(newSHA, "completed", check("test", "completed", "success")))})

	if got, w := waitCI(t, clock, api, "7", "--timeout", "20s"); got.code != output.Timeout || w.State != "pending" || w.buckets() != "test=pass" {
		t.Errorf("got %d %+v", got.code, w)
	}
}

func TestWaitCIPassesWhenTheBranchSaysNothingOfThePullRequest(t *testing.T) {
	tests := map[string]func(*ciWorld){
		// Such as that of a private fork.
		"it cannot be read": func(g *ciWorld) {
			g.brokenPath = "/git/ref/heads/feat/x"
			g.broken = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) }
		},
		// A closed pull request keeps its head, wherever the branch goes.
		"the pull request is closed": func(g *ciWorld) { g.pushed, g.more = oldSHA, `,"state":"closed"` },
	}
	for name, world := range tests {
		t.Run(name, func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock, change{-time.Hour, both(headIs(newSHA), ci(newSHA, "completed", check("test", "completed", "success")), world)})

			if got, w := waitCI(t, clock, api, "7", "--timeout", "10m"); got.code != output.OK || w.State != "passed" || w.ElapsedSeconds != 0 {
				t.Errorf("got %d %q %+v", got.code, got.stderr, w)
			}
		})
	}
}

func TestWaitCISwitchesToANewHead(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock,
		change{0, both(headIs(oldSHA), ci(oldSHA, "in_progress", check("test", "in_progress", "")))},
		change{25 * time.Second, both(headIs(newSHA), ci(oldSHA, "completed", check("test", "completed", "cancelled")))},
		change{55 * time.Second, ci(newSHA, "in_progress", check("test", "in_progress", ""))},
		change{80 * time.Second, ci(newSHA, "completed", check("test", "completed", "success"))},
	)

	got, w := waitCI(t, clock, api, "7", "--timeout", "10m")

	if got.code != output.OK || w.State != "passed" || w.HeadSHA != newSHA {
		t.Errorf("got %d %q %+v", got.code, got.stderr, w)
	}
}

// A job with needs has no check run until the job it needs has finished.
func TestWaitCIWaitsForJobsThatHaveNotStarted(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	build, test := check("build", "completed", "success"), check("test", "completed", "success")
	api := waitAPI(t, clock,
		change{0, both(headIs(newSHA), ci(newSHA, "in_progress", build))},
		change{10 * time.Second, ci(newSHA, "completed", build, test)},
	)

	if got, w := waitCI(t, clock, api, "7", "--timeout", "10m"); got.code != output.OK || w.buckets() != "build=pass test=pass" {
		t.Errorf("got %d %+v", got.code, w)
	}
}

func TestWaitCITellsChecksApartAsCIStatusDoes(t *testing.T) {
	failed := check("test", "completed", "failure")
	passed := check("test", "completed", "success")
	passed.startedAt = "2026-01-01T01:00:00Z"
	failed.suite, passed.suite = 1, 2
	tests := []struct {
		name   string
		second workflowRun
		code   output.ExitCode
	}{
		{"a later run of the same workflow replaces the first", workflowRun{suite: 2, name: "CI", event: "pull_request", status: "completed"}, output.OK},
		{"a job of the same name in another workflow does not", workflowRun{suite: 2, name: "Nightly", event: "pull_request", status: "completed"}, output.CIFailed},
		{"nor does the same workflow for another event", workflowRun{suite: 2, name: "CI", event: "push", status: "completed"}, output.CIFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock, change{0, both(headIs(newSHA), func(g *ciWorld) {
				g.commits[newSHA] = commitCI{runs: []workflowRun{{suite: 1, name: "CI", event: "pull_request", status: "completed"}, tt.second}, checks: []checkRunOf{failed, passed}}
			})})

			if got, w := waitCI(t, clock, api, "7", "--timeout", "1m"); got.code != tt.code {
				t.Errorf("got %d %+v, want %d", got.code, w, tt.code)
			}
		})
	}
}

// Of two runs that started in the same second, ci status keeps the one of the
// older check suite.
func TestWaitCIKeepsTheSameRunAsCIStatusOnATie(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	newer, older := check("test", "completed", "failure"), check("test", "completed", "success")
	newer.suite, newer.id = 2, 10
	older.suite, older.id = 1, 11
	api := waitAPI(t, clock, change{0, both(headIs(newSHA), func(g *ciWorld) {
		g.commits[newSHA] = commitCI{checks: []checkRunOf{newer, older}, runs: []workflowRun{
			{suite: 2, name: "CI", event: "pull_request", status: "completed"},
			{suite: 1, name: "CI", event: "pull_request", status: "completed"},
		}}
	})})

	if got, w := waitCI(t, clock, api, "7", "--timeout", "1m"); got.code != output.OK || w.buckets() != "test=pass" {
		t.Errorf("got %d %s", got.code, w.buckets())
	}
}

// GitHub keeps the workflows it runs by itself, such as Copilot reviewing, out
// of a pull request's checks, but REST lists them. Code scanning is the
// exception.
func TestWaitCILeavesOutWhatGitHubHides(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	copilot, codeQL := check("copilot-pull-request-reviewer", "in_progress", ""), check("Analyze (go)", "completed", "success")
	copilot.suite, codeQL.suite = 1, 2
	api := waitAPI(t, clock, change{0, both(headIs(newSHA), func(g *ciWorld) {
		g.commits[newSHA] = commitCI{checks: []checkRunOf{copilot, codeQL}, runs: []workflowRun{
			{suite: 1, name: "Running Copilot Code Review", event: "dynamic", status: "in_progress", path: "dynamic/agents/copilot-pull-request-reviewer"},
			{suite: 2, name: "CodeQL", event: "dynamic", status: "completed", path: "dynamic/github-code-scanning/codeql"},
		}}
	})})

	if got, w := waitCI(t, clock, api, "7", "--timeout", "1m"); got.code != output.OK || w.buckets() != "Analyze (go)=pass" {
		t.Errorf("got %d %s", got.code, w.buckets())
	}
}

// REST names a code scanning run after its pull request, GraphQL after its
// workflow.
func TestWaitCIRequiredKnowsCodeScanning(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	analyze := check("Analyze (go)", "completed", "failure").asRequired()
	analyze.suite = 1
	api := waitAPI(t, clock, change{0, both(headIs(newSHA), func(g *ciWorld) {
		g.commits[newSHA] = commitCI{checks: []checkRunOf{analyze}, runs: []workflowRun{
			{suite: 1, name: "PR #7", workflow: "CodeQL", event: "dynamic", status: "completed", path: "dynamic/github-code-scanning/codeql"},
		}}
	})})

	if got, w := waitCI(t, clock, api, "7", "--timeout", "1m", "--required"); got.code != output.CIFailed || w.buckets() != "Analyze (go)=fail" {
		t.Errorf("got %d %s", got.code, w.buckets())
	}
}

func TestWaitCIReadsEveryPage(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	var checks []checkRunOf
	for i := range 150 {
		checks = append(checks, check(fmt.Sprintf("job-%d", i), "completed", "success"))
	}
	checks[149].conclusion = "failure"
	api := waitAPI(t, clock, change{0, both(headIs(newSHA), ci(newSHA, "completed", checks...))})

	if got, w := waitCI(t, clock, api, "7", "--timeout", "1m"); got.code != output.CIFailed || len(w.Checks) != 150 {
		t.Errorf("got %d with %d checks", got.code, len(w.Checks))
	}
}

func TestWaitCIRequiredJudgesOnlyRequiredChecks(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	flaky := check("flaky", "completed", "failure")
	api := waitAPI(t, clock,
		change{0, both(headIs(newSHA), ci(newSHA, "in_progress", flaky))},
		change{50 * time.Second, ci(newSHA, "in_progress", flaky, check("test", "in_progress", "").asRequired())},
		change{90 * time.Second, ci(newSHA, "completed", flaky, check("test", "completed", "success").asRequired())},
	)

	got, w := waitCI(t, clock, api, "7", "--timeout", "10m", "--required")

	if got.code != output.OK || w.State != "passed" || w.buckets() != "test=pass" {
		t.Errorf("got %d %q %+v", got.code, got.stderr, w)
	}
	if n := api.count("graphql"); n != 2 {
		t.Errorf("asked GraphQL %d times, want once for each check that appeared", n)
	}
}

func TestWaitCIRequiredWithNoRequiredChecks(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, change{0, both(headIs(newSHA), ci(newSHA, "completed", check("flaky", "completed", "failure")))})

	if got, w := waitCI(t, clock, api, "7", "--timeout", "10m", "--required"); got.code != output.OK || !w.NoChecks || len(w.Checks) != 0 {
		t.Errorf("got %d %+v", got.code, w)
	}
}

func TestWaitCIRetriesFailuresThatMayPass(t *testing.T) {
	tests := map[string]http.HandlerFunc{
		"502":                  func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) },
		"a dropped connection": func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
	}
	for name, broken := range tests {
		t.Run(name, func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock,
				change{0, both(headIs(newSHA), ci(newSHA, "in_progress", check("test", "in_progress", "")), func(g *ciWorld) { g.broken = broken })},
				change{30 * time.Second, func(g *ciWorld) { g.broken = nil }},
				change{60 * time.Second, ci(newSHA, "completed", check("test", "completed", "success"))},
			)

			if got, w := waitCI(t, clock, api, "7", "--timeout", "10m"); got.code != output.OK || got.stderr != "" || w.State != "passed" {
				t.Errorf("got %d %q %+v", got.code, got.stderr, w)
			}
		})
	}
}

func TestWaitCITimeoutSaysWhatKeptFailing(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, change{0, func(g *ciWorld) {
		g.broken = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }
	}})

	got, w := waitCI(t, clock, api, "7", "--timeout", "20s")

	if got.code != output.Timeout || w.State != "none" || w.NoChecks || w.Checks == nil {
		t.Errorf("got %d %q", got.code, got.stdout)
	}
	if e := jsonError(t, got.stderr); !strings.Contains(e["message"].(string), "503") {
		t.Errorf("error = %v", e)
	}
}

func TestWaitCITimeoutKeepsWhatItLastSaw(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock,
		change{0, both(headIs(newSHA), ci(newSHA, "in_progress", check("test", "in_progress", "")))},
		change{10 * time.Second, func(g *ciWorld) {
			g.brokenPath = "/check-runs"
			g.broken = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }
		}},
	)

	if got, w := waitCI(t, clock, api, "7", "--timeout", "20s"); got.code != output.Timeout || w.State != "pending" || w.buckets() != "test=pending" {
		t.Errorf("got %d %+v", got.code, w)
	}
}

func TestWaitCIStopsAtOnceOnFailuresThatStay(t *testing.T) {
	status := func(code int, header ...string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			for i := 0; i < len(header); i += 2 {
				w.Header().Set(header[i], header[i+1])
			}
			w.WriteHeader(code)
			fmt.Fprint(w, `{"message":"no"}`)
		}
	}
	tests := []struct {
		name   string
		broken http.HandlerFunc
		code   output.ExitCode
	}{
		{"401", status(401), output.Unauthorized},
		{"403", status(403), output.Forbidden},
		{"404", status(404), output.NotFound},
		{"rate limit", status(403, "X-RateLimit-Remaining", "0", "X-RateLimit-Reset", "4102444800"), output.RateLimited},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock,
				change{0, both(headIs(newSHA), ci(newSHA, "in_progress", check("test", "in_progress", "")))},
				change{10 * time.Second, func(g *ciWorld) { g.broken = tt.broken }},
			)

			got, _ := waitCI(t, clock, api, "7", "--timeout", "10m")

			if got.code != tt.code || got.stdout != "" || clock.elapsed() != 10*time.Second {
				t.Errorf("got %d %q after %s, want %d", got.code, got.stdout, clock.elapsed(), tt.code)
			}
		})
	}
}

func TestWaitCIStopsWhenCancelled(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	ctx, cancel := context.WithCancel(t.Context())
	api := waitAPI(t, clock,
		change{0, both(headIs(newSHA), ci(newSHA, "in_progress", check("test", "in_progress", "")))},
		change{10 * time.Second, func(*ciWorld) { cancel() }},
	)

	got := run(t, opts{api: api.Server, clock: clock, ctx: ctx}, "wait", "ci", "7", "--timeout", "10m")

	if got.code == output.OK || clock.elapsed() > 30*time.Second {
		t.Errorf("got %d after %s", got.code, clock.elapsed())
	}
}

func TestWaitCINeedsAUsableTimeoutAndGrace(t *testing.T) {
	tests := []struct {
		args []string
		says string
	}{
		{nil, "timeout"},
		{[]string{"--timeout", "0"}, "--timeout"},
		{[]string{"--timeout", "1m", "--grace", "-1s"}, "--grace"},
	}
	for _, tt := range tests {
		got := run(t, opts{}, append([]string{"wait", "ci", "7"}, tt.args...)...)

		if got.code != output.Usage || !strings.Contains(got.stderr, tt.says) {
			t.Errorf("%v: got %d %q, want 2 naming %s", tt.args, got.code, got.stderr, tt.says)
		}
	}
}

func TestWaitCIReportsProgressOnlyToATerminal(t *testing.T) {
	for _, terminal := range []bool{true, false} {
		t.Run(fmt.Sprint(terminal), func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock,
				change{0, headIs(newSHA)},
				change{10 * time.Second, ci(newSHA, "queued", check("test", "queued", ""))},
				change{30 * time.Second, ci(newSHA, "in_progress", check("test", "in_progress", ""))},
				change{60 * time.Second, ci(newSHA, "completed", check("test", "completed", "success"))},
			)

			got := run(t, opts{api: api.Server, clock: clock, errTerminal: terminal}, "wait", "ci", "7", "--timeout", "10m")

			want := ""
			if terminal {
				want = "2222222 none\n2222222 pending (1 pending)\n2222222 passed (1 pass)\n"
			}
			if got.code != output.OK || got.stderr != want {
				t.Errorf("stderr = %q, want %q", got.stderr, want)
			}
			if stdout := "state:\tpassed\nhead_sha:\t" + newSHA + "\nchecks:\t1 pass\n"; got.stdout != stdout {
				t.Errorf("stdout = %q, want %q", got.stdout, stdout)
			}
		})
	}
}

// wideTerminal is the size of a terminal that the test never resizes.
func wideTerminal() (width, height int, ok bool) { return 80, 24, true }

func TestWaitMergeableShowsWhatItWaitsForAtATerminal(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock,
		change{0, both(headIs(newSHA), func(g *ciWorld) { g.mergeable = "blocked" })},
		change{10 * time.Second, ci(newSHA, "in_progress", check("fast", "completed", "success"), check("slow", "in_progress", ""))},
		change{60 * time.Second, both(ci(newSHA, "completed", check("fast", "completed", "success"), check("slow", "completed", "success")), func(g *ciWorld) { g.mergeable = "clean" })},
	)

	got := run(t, opts{api: api.Server, clock: clock, errTerminal: true, errSize: wideTerminal}, "wait", "mergeable", "7", "--timeout", "10m")

	screens := strings.Split(got.stderr, "\r\x1b[J")
	if got.code != output.OK || screens[len(screens)-1] != "" {
		t.Fatalf("got %d, and this stays on the terminal: %q", got.code, screens[len(screens)-1])
	}
	if want := "\n  pending "; !strings.Contains(got.stderr, want) || !strings.Contains(got.stderr, "giving up in 9m55s. Press Ctrl+C to stop.\x1b[?7h") {
		t.Errorf("the first screens are %q", screens[:min(len(screens), 3)])
	}
}

func TestWaitScreenFitsTheTerminal(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	var checks []checkRunOf
	for i := range 30 {
		checks = append(checks, check(fmt.Sprintf("日本語の長い名前の検査 %d", i), "in_progress", ""))
	}
	api := waitAPI(t, clock, change{0, headIs(newSHA)}, change{0, ci(newSHA, "in_progress", checks...)})
	small := func() (int, int, bool) { return 40, 10, true }

	got := run(t, opts{api: api.Server, clock: clock, errTerminal: true, errSize: small}, "wait", "mergeable", "7", "--timeout", "3s")

	screen, _, _ := strings.Cut(strings.Split(got.stderr, "\x1b[?7l")[1], "\x1b[?7h")
	lines := strings.Split(screen, "\n")
	if len(lines) != 9 || lines[7] != "  and 24 more" {
		t.Errorf("got %d lines: %q", len(lines), lines)
	}
	for _, line := range lines {
		if w := runewidth.StringWidth(line); w >= 40 {
			t.Errorf("%q takes %d columns", line, w)
		}
	}
}

func TestWaitGivesBackTheTerminalWhenInterrupted(t *testing.T) {
	githubRepo(t)
	ctx, cancel := context.WithCancel(t.Context())
	clock := &interruptingClock{cancel: cancel}
	api := waitAPI(t, &clock.fakeClock, change{0, headIs(newSHA)})

	got := run(t, opts{api: api.Server, clock: clock, ctx: ctx, errTerminal: true, errSize: wideTerminal}, "wait", "mergeable", "7", "--timeout", "10m")

	if got.code != output.Unexpected || !strings.HasSuffix(got.stderr, "\r\x1b[Jinterrupted\n") {
		t.Errorf("got %d, stderr %q", got.code, got.stderr)
	}
}
