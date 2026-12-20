package commands_test

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

// rerunRun is a GitHub Actions run of pull request 7's head. Each of its jobs
// is "name conclusion", without a conclusion while it has not finished.
type rerunRun struct {
	id                 int
	status, conclusion string
	jobs               []string
	// refuse is the message GitHub answers a rerun with, with a 403.
	refuse string
}

func (r rerunRun) url() string {
	return fmt.Sprintf("https://github.com/o/r/actions/runs/%d", r.id)
}

// rerunWorld serves runs, and external, which are check runs as JSON that
// belong to no run in o/r.
func rerunWorld(runs []rerunRun, external ...string) map[string]route {
	world := map[string]route{
		"GET /repos/o/r/pulls/7":                       reply(200, `{"number":7,"base":{"ref":"main"},"head":{"ref":"feat/x","sha":"`+newSHA+`","repo":{"full_name":"o/r"}}}`),
		"GET /repos/o/r/commits/" + newSHA + "/status": reply(200, `{"statuses":[]}`),
	}
	var all []string
	checks := external
	for _, r := range runs {
		run := fmt.Sprintf(`{"id":%d,"name":"CI %d","event":"pull_request","status":%q,"conclusion":%s,"check_suite_id":%d,"html_url":%q}`,
			r.id, r.id, r.status, nullable(r.conclusion), r.id, r.url())
		all = append(all, run)
		var jobs []string
		for i, j := range r.jobs {
			name, conclusion, _ := strings.Cut(j, " ")
			status := "completed"
			if conclusion == "" {
				status = "in_progress"
			}
			link := fmt.Sprintf("%s/job/%d", r.url(), i+1)
			jobs = append(jobs, fmt.Sprintf(`{"name":%q,"status":%q,"conclusion":%s,"html_url":%q}`, name, status, nullable(conclusion), link))
			checks = append(checks, fmt.Sprintf(`{"id":%d,"name":%q,"status":%q,"conclusion":%s,"details_url":%q,"check_suite":{"id":%d}}`,
				r.id*10+i, name, status, nullable(conclusion), link, r.id))
		}
		path := fmt.Sprintf("/repos/o/r/actions/runs/%d", r.id)
		world["GET "+path] = reply(200, run)
		world["GET "+path+"/jobs"] = reply(200, fmt.Sprintf(`{"jobs":[%s]}`, strings.Join(jobs, ",")))
		world["POST "+path+"/rerun-failed-jobs"] = reply(http.StatusCreated, `{}`)
		if r.refuse != "" {
			world["POST "+path+"/rerun-failed-jobs"] = reply(http.StatusForbidden, fmt.Sprintf(`{"message":%q}`, r.refuse))
		}
	}
	world["GET /repos/o/r/actions/runs"] = func(c restCall) (int, string) {
		if !strings.Contains(c.Query, "head_sha="+newSHA) {
			return 200, `{"workflow_runs":[]}`
		}
		return 200, fmt.Sprintf(`{"workflow_runs":[%s]}`, strings.Join(all, ","))
	}
	world["GET /repos/o/r/commits/"+newSHA+"/check-runs"] = reply(200, fmt.Sprintf(`{"check_runs":[%s]}`, strings.Join(checks, ",")))
	return world
}

func externalCheck(name, conclusion, link string) string {
	return fmt.Sprintf(`{"id":1,"name":%q,"status":"completed","conclusion":%q,"details_url":%q,"check_suite":{"id":999}}`, name, conclusion, link)
}

type rerunJSON struct {
	RunID               *int `json:"run_id"`
	Workflow, URL, Note string
	Jobs                []string
	Requested           bool
}

func rerunPath(id int) string {
	return fmt.Sprintf("POST /repos/o/r/actions/runs/%d/rerun-failed-jobs", id)
}

func TestCIRerunRunsOnlyFailedJobsAgain(t *testing.T) {
	githubRepo(t)
	api := restAPI(t, rerunWorld([]rerunRun{
		{id: 1, status: "completed", conclusion: "failure", jobs: []string{"a failure", "b success", "c cancelled"}},
		{id: 2, status: "completed", conclusion: "success", jobs: []string{"d success", "e skipped"}},
		{id: 3, status: "completed", conclusion: "cancelled", jobs: []string{"f cancelled"}},
	}, externalCheck("cov", "failure", "https://cov.example/1")))

	got := run(t, opts{api: api.Server}, "ci", "rerun", "7", "--json")

	if got.code != output.OK || got.stderr != "" {
		t.Fatalf("got %d %s", got.code, got.stderr)
	}
	if want := []string{rerunPath(1), rerunPath(3)}; !reflect.DeepEqual(api.Writes(), want) {
		t.Errorf("wrote %v, want %v", api.Writes(), want)
	}
	jobs := map[string][]string{}
	for _, r := range decode[[]rerunJSON](t, got.stdout) {
		if r.Requested != (r.RunID != nil) || r.Requested == (r.Note != "") {
			t.Errorf("got %+v", r)
		}
		jobs[r.URL] = r.Jobs
	}
	if want := map[string][]string{"https://github.com/o/r/actions/runs/1": {"a", "c"}, "https://github.com/o/r/actions/runs/3": {"f"}, "https://cov.example/1": {"cov"}}; !reflect.DeepEqual(jobs, want) {
		t.Errorf("got %v, want %v", jobs, want)
	}
	log := auditLog(t)
	if len(log) != 1 || log[0]["repo"] != "o/r" || log[0]["target"] != "#7 run 1 run 3" ||
		!reflect.DeepEqual(log[0]["result"], map[string]any{"status": 201.0, "url": "https://github.com/o/r/actions/runs/3"}) {
		t.Errorf("log = %v", log)
	}
}

func TestCIRerunSaysWhatCannotRunAgain(t *testing.T) {
	githubRepo(t)
	passed := rerunRun{id: 1, status: "completed", conclusion: "success", jobs: []string{"a success"}}
	going := rerunRun{id: 2, status: "in_progress", jobs: []string{"b failure", "c"}}
	failed := rerunRun{id: 3, status: "completed", conclusion: "failure", jobs: []string{"d failure"}}
	refused, forbidden := failed, failed
	refused.refuse = "Unable to retry this workflow run because it was created over a month ago"
	forbidden.refuse = "Resource not accessible by personal access token"
	cov := externalCheck("cov", "failure", "https://cov.example/1")
	for _, tt := range []struct {
		name     string
		runs     []rerunRun
		external []string
		code     output.ExitCode
		kind     string
		writes   []string
	}{
		{"nothing failed", []rerunRun{passed}, nil, output.OK, "", nil},
		{"nothing failed yet", []rerunRun{{id: 2, status: "in_progress", jobs: []string{"c"}}}, nil, output.Pending, "pending", nil},
		{"its run goes on", []rerunRun{going}, nil, output.Pending, "run_in_progress", nil},
		{"one run goes on, another finished", []rerunRun{going, failed}, nil, output.Pending, "run_in_progress", []string{rerunPath(3)}},
		{"only another service failed", []rerunRun{passed}, []string{cov}, output.Unmet, "not_actions", nil},
		{"a link to a run of another repository", nil, []string{externalCheck("x", "failure", "https://github.com/x/y/actions/runs/3/job/1")}, output.Unmet, "not_actions", nil},
		{"GitHub refuses", []rerunRun{refused}, nil, output.Unmet, "rerun_refused", []string{rerunPath(3)}},
		{"the credential may not", []rerunRun{forbidden}, nil, output.Forbidden, "missing_scope", []string{rerunPath(3)}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			api := restAPI(t, rerunWorld(tt.runs, tt.external...))

			got := run(t, opts{api: api.Server}, "ci", "rerun", "7", "--json")

			if got.code != tt.code || !reflect.DeepEqual(api.Writes(), tt.writes) {
				t.Errorf("got %d %s, wrote %v", got.code, got.stderr, api.Writes())
			}
			if tt.kind != "" && jsonError(t, got.stderr)["kind"] != tt.kind {
				t.Errorf("got %s, want kind %s", got.stderr, tt.kind)
			}
			for _, r := range decode[[]rerunJSON](t, got.stdout) {
				if r.Requested == (r.Note != "") {
					t.Errorf("got %+v, want a note exactly when it does not run again", r)
				}
			}
		})
	}
}

func TestCIRerunDryRunSendsNothing(t *testing.T) {
	githubRepo(t)
	going := rerunRun{id: 2, status: "in_progress", jobs: []string{"b failure", "c"}}
	failed := rerunRun{id: 3, status: "completed", conclusion: "failure", jobs: []string{"d failure"}}
	for _, tt := range []struct {
		name   string
		runs   []rerunRun
		code   output.ExitCode
		stdout string
	}{
		{"one can run again", []rerunRun{going, failed}, output.OK, `{"operations":[{"method":"POST","path":"/repos/o/r/actions/runs/3/rerun-failed-jobs"}]}` + "\n"},
		{"none can", []rerunRun{going}, output.Pending, ""},
		{"none failed", nil, output.OK, `{"operations":[]}` + "\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			api := restAPI(t, rerunWorld(tt.runs))

			got := run(t, opts{api: api.Server}, "ci", "rerun", "7", "--dry-run", "--json")

			if got.code != tt.code || got.stdout != tt.stdout || len(api.Writes()) != 0 || len(auditLog(t)) != 0 {
				t.Errorf("got %d %q %s, wrote %v, log %v", got.code, got.stdout, got.stderr, api.Writes(), auditLog(t))
			}
		})
	}
}

func TestRunRerunTakesARunID(t *testing.T) {
	githubRepo(t)
	runs := []rerunRun{
		{id: 1, status: "completed", conclusion: "failure", jobs: []string{"a failure", "b success"}},
		{id: 2, status: "completed", conclusion: "success", jobs: []string{"c success"}},
		// An invalid workflow file fails the run without a job.
		{id: 3, status: "completed", conclusion: "startup_failure", refuse: "This workflow run cannot be retried"},
	}
	for _, tt := range []struct {
		args   []string
		code   output.ExitCode
		writes []string
		stderr string
	}{
		{[]string{"1", "--failed"}, output.OK, []string{rerunPath(1)}, ""},
		{[]string{"2", "--failed"}, output.OK, nil, ""},
		{[]string{"3", "--failed"}, output.Unmet, []string{rerunPath(3)}, "cannot be retried"},
		{[]string{"1"}, output.Usage, nil, "--failed"},
		{[]string{"feat/x", "--failed"}, output.Usage, nil, "not a run ID"},
	} {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			api := restAPI(t, rerunWorld(runs))

			got := run(t, opts{api: api.Server}, append([]string{"run", "rerun"}, tt.args...)...)

			if got.code != tt.code || !reflect.DeepEqual(api.Writes(), tt.writes) || !strings.Contains(got.stderr, tt.stderr) {
				t.Errorf("got %d %s, wrote %v", got.code, got.stderr, api.Writes())
			}
		})
	}
}

func TestCIRerunForAPerson(t *testing.T) {
	githubRepo(t)
	failed := rerunRun{id: 1, status: "completed", conclusion: "failure", jobs: []string{"a failure", "b failure"}}

	again := run(t, opts{api: restAPI(t, rerunWorld([]rerunRun{failed}, externalCheck("cov", "failure", "https://cov.example/1"))).Server}, "ci", "rerun", "7")
	none := run(t, opts{api: restAPI(t, rerunWorld(nil)).Server}, "ci", "rerun", "7")

	want := "RUN_ID  WORKFLOW  JOBS  REQUESTED  NOTE\n" +
		"1       CI 1      a, b  true       \n" +
		"                  cov   false      cov is not a GitHub Actions job, so ghm cannot run it again\n"
	if again.code != output.OK || again.stdout != want {
		t.Errorf("got %d\n%s\nwant\n%s", again.code, again.stdout, want)
	}
	if none.code != output.OK || none.stdout != "no failed checks\n" {
		t.Errorf("got %d %q", none.code, none.stdout)
	}
}
