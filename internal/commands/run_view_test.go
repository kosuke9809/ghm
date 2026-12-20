package commands_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

func runJSON(id int) string {
	return fmt.Sprintf(`{"id":%d,"name":"its own name","display_title":"Fix","head_branch":"feat/x","head_sha":"abc","event":"push","status":"completed",`+
		`"conclusion":"failure","run_number":3,"run_attempt":2,"workflow_id":9,"html_url":"https://github.com/o/r/actions/runs/%d",`+
		`"created_at":"2026-01-01T00:00:00Z","run_started_at":"2026-01-01T00:00:01Z","updated_at":"2026-01-01T00:00:02Z"}`, id, id)
}

// paged serves api with the Link header that GitHub gives a list of 150 runs.
func paged(t *testing.T, api *fakeREST) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		per, _ := strconv.Atoi(q.Get("per_page"))
		page, _ := strconv.Atoi(q.Get("page"))
		if page = max(page, 1); strings.HasSuffix(r.URL.Path, "/runs") && page*per < 150 {
			q.Set("page", strconv.Itoa(page+1))
			w.Header().Set("Link", fmt.Sprintf(`<https://api.github.com%s?%s>; rel="next"`, r.URL.Path, q.Encode()))
		}
		api.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

// runsWorld serves runs 1 to 150, a page at a time, of the workflow check.
func runsWorld() map[string]route {
	list := func(c restCall) (int, string) {
		q, _ := url.ParseQuery(c.Query)
		var per, page int
		_, _ = fmt.Sscan(q.Get("per_page")+" "+q.Get("page"), &per, &page)
		var runs []string
		for id := max(page-1, 0)*per + 1; id <= min(max(page, 1)*per, 150); id++ {
			runs = append(runs, runJSON(id))
		}
		return 200, fmt.Sprintf(`{"total_count":150,"workflow_runs":[%s]}`, strings.Join(runs, ","))
	}
	return map[string]route{
		"GET /repos/o/r/actions/runs":             list,
		"GET /repos/o/r/actions/workflows/9/runs": list,
		"GET /repos/o/r/actions/workflows/9":      reply(200, `{"id":9,"name":"check"}`),
		"GET /repos/o/r/actions/workflows": reply(200, `{"workflows":[{"id":9,"name":"check","path":".github/workflows/check.yml"},`+
			`{"id":10,"name":"twice","path":".github/workflows/a.yml"},{"id":11,"name":"twice","path":".github/workflows/b.yml"}]}`),
	}
}

func TestRunListPrintsRunsAsGhDoes(t *testing.T) {
	githubRepo(t)
	api := restAPI(t, runsWorld())

	got := run(t, opts{api: api.Server}, "run", "list", "-L", "1", "-b", "feat/x", "-c", "abc", "-e", "push", "-s", "failure", "-u", "me", "--created", ">=2026-01-01", "--json")

	want := `[{"databaseId":1,"status":"completed","conclusion":"failure","workflowName":"check","displayTitle":"Fix","headBranch":"feat/x","event":"push",` +
		`"name":"its own name","headSha":"abc","createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:02Z","startedAt":"2026-01-01T00:00:01Z",` +
		`"attempt":2,"number":3,"workflowDatabaseId":9,"url":"https://github.com/o/r/actions/runs/1"}]` + "\n"
	if got.code != output.OK || got.stdout != want {
		t.Errorf("got %d %s%s\nwant %s", got.code, got.stdout, got.stderr, want)
	}
	call, _ := api.Find("GET", "/repos/o/r/actions/runs")
	q, _ := url.ParseQuery(call.Query)
	for key, want := range map[string]string{"branch": "feat/x", "head_sha": "abc", "event": "push", "status": "failure", "actor": "me", "created": ">=2026-01-01", "per_page": "1"} {
		if q.Get(key) != want {
			t.Errorf("asked for %s=%q, want %q", key, q.Get(key), want)
		}
	}
}

func TestRunListLimitsAndSelects(t *testing.T) {
	githubRepo(t)
	for _, tt := range []struct {
		args   []string
		code   output.ExitCode
		runs   int
		path   string
		stderr string
	}{
		{nil, output.OK, 20, "/repos/o/r/actions/runs", ""},
		{[]string{"-L", "120"}, output.OK, 120, "/repos/o/r/actions/runs", ""},
		{[]string{"-L", "500"}, output.OK, 150, "/repos/o/r/actions/runs", ""},
		{[]string{"-w", "Check"}, output.OK, 20, "/repos/o/r/actions/workflows/9/runs", ""},
		{[]string{"-w", "check.yml"}, output.OK, 20, "/repos/o/r/actions/workflows/9/runs", ""},
		{[]string{"-w", "9"}, output.OK, 20, "/repos/o/r/actions/workflows/9/runs", ""},
		{[]string{"-w", "nope"}, output.NotFound, 0, "", "nope"},
		{[]string{"-w", "twice"}, output.Usage, 0, "", `"a.yml", "b.yml"`},
		{[]string{"-s", "bogus"}, output.Usage, 0, "", "--status"},
		{[]string{"-L", "0"}, output.Usage, 0, "", "--limit"},
	} {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			api := restAPI(t, runsWorld())

			got := run(t, opts{api: paged(t, api)}, append([]string{"run", "list"}, tt.args...)...)

			if got.code != tt.code || !strings.Contains(got.stderr, tt.stderr) {
				t.Fatalf("got %d %s", got.code, got.stderr)
			}
			if tt.code != output.OK {
				return
			}
			if rows := strings.Count(got.stdout, "\n") - 1; rows != tt.runs {
				t.Errorf("got %d runs, want %d", rows, tt.runs)
			}
			if _, ok := api.Find("GET", tt.path); !ok {
				t.Errorf("did not ask for %s: %v", tt.path, api.Calls())
			}
		})
	}
}

// viewAPI serves run 1 with jobs, each a member of the API's jobs list, and
// the logs of those in logs.
func viewAPI(t *testing.T, status string, logs map[int]fakeJob, jobs ...string) opts {
	t.Helper()
	o := logsAPI(t, logs)
	inner := o.api.Config.Handler
	mux := http.NewServeMux()
	mux.Handle("/", inner)
	mux.HandleFunc("GET /repos/o/r/actions/runs/1", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, strings.Replace(runJSON(1), `"status":"completed"`, fmt.Sprintf(`"status":%q`, status), 1))
	})
	mux.HandleFunc("GET /repos/o/r/actions/runs/1/jobs", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"jobs":[%s]}`, strings.Join(jobs, ","))
	})
	mux.HandleFunc("GET /repos/o/r/actions/workflows/9", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"id":9,"name":"check"}`) })
	for _, j := range jobs {
		id := int(decode[map[string]any](t, j)["id"].(float64))
		mux.HandleFunc(fmt.Sprintf("GET /repos/o/r/actions/jobs/%d", id), func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, j) })
	}
	o.api = httptest.NewServer(mux)
	t.Cleanup(o.api.Close)
	return o
}

func viewedJob(id int, name, status, conclusion string, steps ...string) string {
	b, _ := json.Marshal(map[string]any{"id": id, "run_id": 1, "name": name, "status": status, "conclusion": conclusion, "started_at": "2026-01-01T00:00:00Z",
		"html_url": fmt.Sprintf("https://github.com/o/r/actions/runs/1/job/%d", id), "steps": json.RawMessage("[" + strings.Join(steps, ",") + "]")})
	return string(b)
}

func TestRunViewShowsTheRunAndItsJobs(t *testing.T) {
	githubRepo(t)
	jobs := []string{viewedJob(11, "test", "completed", "failure", step("set up", "success", "2026-01-01T00:00:00Z", "2026-01-01T00:00:01Z"), failedStep), viewedJob(12, "lint", "in_progress", "")}
	api := viewAPI(t, "completed", nil, jobs...)

	text := run(t, api, "run", "view", "1")
	asJSON := run(t, api, "run", "view", "1", "--json", "databaseId,workflowName,jobs")
	one := run(t, api, "run", "view", "--job", "12", "--json", "--jq", ".jobs[].name")
	other := run(t, api, "run", "view", "2", "--job", "12")

	want := "databaseId:\t1\nstatus:\tcompleted\nconclusion:\tfailure\nworkflowName:\tcheck\ndisplayTitle:\tFix\nheadBranch:\tfeat/x\nevent:\tpush\n" +
		"url:\thttps://github.com/o/r/actions/runs/1\njob:\t11\tfailure\ttest\tfailed at Run make check\njob:\t12\tin_progress\tlint\n"
	if text.code != output.OK || text.stdout != want {
		t.Errorf("got %d\n%s%s\nwant\n%s", text.code, text.stdout, text.stderr, want)
	}
	got := decode[map[string]any](t, asJSON.stdout)
	job := got["jobs"].([]any)[0].(map[string]any)
	if got["workflowName"] != "check" || job["databaseId"] != 11.0 || job["completedAt"] != "0001-01-01T00:00:00Z" || len(job["steps"].([]any)) != 2 {
		t.Errorf("got %v", got)
	}
	if one.stdout != "lint\n" || other.code != output.Usage || !strings.Contains(other.stderr, "belongs to run 1") {
		t.Errorf("--job 12: got %q; with run 2: %d %s", one.stdout, other.code, other.stderr)
	}
}

func TestRunViewShowsWholeLogs(t *testing.T) {
	githubRepo(t)
	long := logOf(numbered("line ", 80)...)
	failed, passed := viewedJob(1, "test", "completed", "failure", failedStep), viewedJob(2, "lint", "completed", "success")
	going, skipped := viewedJob(3, "slow", "in_progress", ""), viewedJob(4, "deploy", "completed", "skipped")
	logs := map[int]fakeJob{1: {log: long}, 2: {log: logOf("all fine")}}
	for _, tt := range []struct {
		name, flag, status string
		jobs               []string
		code               output.ExitCode
		has                []string
		lacks              string
	}{
		{"the failed job", "--log-failed", "completed", []string{failed, passed, skipped}, output.OK, []string{"line 1\n", "line 80\n"}, "all fine"},
		{"every finished job", "--log", "in_progress", []string{failed, passed, going, skipped}, output.OK, []string{"line 80\n", "all fine\n", "still pending: 1"}, "deploy"},
		{"nothing failed", "--log-failed", "completed", []string{passed}, output.OK, []string{"no failed jobs\n"}, "all fine"},
		{"nothing failed yet", "--log-failed", "in_progress", []string{passed, going}, output.Pending, nil, "no failed jobs"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := run(t, viewAPI(t, tt.status, logs, tt.jobs...), "run", "view", "1", tt.flag)

			assertNoSecret(t, got)
			assertNoSignature(t, got)
			if got.code != tt.code || strings.Contains(got.stdout, tt.lacks) {
				t.Errorf("got %d %s\n%s", got.code, got.stderr, got.stdout)
			}
			for _, s := range tt.has {
				if !strings.Contains(got.stdout, s) {
					t.Errorf("stdout lacks %q", s)
				}
			}
		})
	}
	expired := run(t, viewAPI(t, "completed", map[int]fakeJob{1: {logStatus: http.StatusGone}}, failed), "run", "view", "1", "--log-failed")
	if expired.code != output.NotFound || !strings.Contains(expired.stderr, "expired") {
		t.Errorf("expired: got %d %s", expired.code, expired.stderr)
	}
}

func TestRunViewRejectsWhatItCannotShow(t *testing.T) {
	githubRepo(t)
	for _, args := range [][]string{{}, {"feat/x"}, {"1", "--log", "--log-failed"}, {"1", "--log", "--json"}} {
		if got := run(t, opts{}, append([]string{"run", "view"}, args...)...); got.code != output.Usage || got.stdout != "" {
			t.Errorf("%v: got %d %s", args, got.code, got.stderr)
		}
	}
}

func TestRunCommandsHaveAllOfGhsFields(t *testing.T) {
	githubRepo(t)
	fields := strings.Split("attempt,conclusion,createdAt,databaseId,displayTitle,event,headBranch,headSha,jobs,name,number,startedAt,status,updatedAt,url,workflowDatabaseId,workflowName", ",")

	got := run(t, viewAPI(t, "completed", nil), "run", "view", "1", "--json", "--jq", "keys")

	if !reflect.DeepEqual(decode[[]string](t, got.stdout), fields) {
		t.Errorf("got %s, want %v", got.stdout, fields)
	}
}
