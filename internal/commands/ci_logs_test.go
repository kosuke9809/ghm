package commands_test

import (
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

var update = flag.Bool("update", false, "rewrite the .want files")

// fakeJob is a GitHub Actions job that failed. Its log is at the log host, or
// logStatus is what the API answers instead of redirecting there. Without a
// log, the log host answers 404.
type fakeJob struct {
	steps, log  string
	logStatus   int
	annotations string
}

// jobCheck is the check run of the GitHub Actions job id.
func jobCheck(name, conclusion string, id int) string {
	link := fmt.Sprintf("https://github.com/o/r/actions/runs/1/job/%d", id)
	return strings.Replace(checkRun(name, "COMPLETED", conclusion, false, "2026-01-01T00:00:00Z"), "https://ci.example/"+name, link, 1)
}

func step(name, conclusion, started, completed string) string {
	return fmt.Sprintf(`{"name":%q,"status":"completed","conclusion":%q,"started_at":%q,"completed_at":%q}`, name, conclusion, started, completed)
}

// failedStep ran in the minute of the lines that logOf writes.
var failedStep = step("Run make check", "failure", "2026-01-01T00:00:00Z", "2026-01-01T00:00:59Z")

// logOf is the log of a job whose only step printed lines and failed.
func logOf(lines ...string) string {
	var b strings.Builder
	header := []string{"##[group]Run make check", "make check", "shell: /usr/bin/bash -e {0}", "##[endgroup]"}
	for i, l := range append(append(header, lines...), "##[error]Process completed with exit code 2.", "Post job cleanup.") {
		fmt.Fprintf(&b, "2026-01-01T00:00:%02d.%07dZ %s\n", i/1000, i%1000, l)
	}
	return b.String()
}

// logsAPI serves pull request 7, whose checks are contexts, and the jobs they
// belong to. The logs are on an https host of their own, which fails the test
// when it gets a credential.
func logsAPI(t *testing.T, jobs map[int]fakeJob, contexts ...string) opts {
	t.Helper()
	logHost := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || strings.Contains(fmt.Sprint(r.Header), secret) {
			t.Error("the log host got the credential")
		}
		if r.URL.Query().Get("sig") != signature {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var id int
		_, _ = fmt.Sscanf(r.URL.Path, "/%d.txt", &id)
		if jobs[id].log == "" {
			w.WriteHeader(http.StatusNotFound)
		}
		fmt.Fprint(w, jobs[id].log)
	}))
	t.Cleanup(logHost.Close)
	checks := checksAPI(t, contexts...)
	mux := http.NewServeMux()
	mux.Handle("POST /graphql", checks.Config.Handler)
	serve := func(pattern string, respond func(http.ResponseWriter, *http.Request, fakeJob)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			var id int
			_, _ = fmt.Sscan(r.PathValue("id"), &id)
			job, ok := jobs[id]
			if !ok {
				t.Errorf("unexpected request %s", r.URL.Path)
			}
			respond(w, r, job)
		})
	}
	serve("GET /repos/o/r/actions/jobs/{id}", func(w http.ResponseWriter, r *http.Request, job fakeJob) {
		fmt.Fprintf(w, `{"id":%s,"steps":[%s]}`, r.PathValue("id"), job.steps)
	})
	serve("GET /repos/o/r/actions/jobs/{id}/logs", func(w http.ResponseWriter, r *http.Request, job fakeJob) {
		if job.logStatus != 0 {
			w.WriteHeader(job.logStatus)
			return
		}
		http.Redirect(w, r, logHost.URL+"/"+r.PathValue("id")+".txt?sig="+signature, http.StatusFound)
	})
	serve("GET /repos/o/r/check-runs/{id}/annotations", func(w http.ResponseWriter, _ *http.Request, job fakeJob) {
		fmt.Fprintf(w, `[%s]`, job.annotations)
	})
	api := httptest.NewServer(mux)
	t.Cleanup(api.Close)
	return opts{api: api, logHost: logHost.Client().Transport}
}

type failedCheckJSON struct {
	Name, State, Note, Log string
	DetailsURL             string   `json:"details_url"`
	JobID                  *int     `json:"job_id"`
	FailedSteps            []string `json:"failed_steps"`
}

// excerptOf is what ci logs shows of a job with this log.
func excerptOf(t *testing.T, log string, steps ...string) string {
	t.Helper()
	githubRepo(t)
	got := run(t, logsAPI(t, map[int]fakeJob{1: {steps: strings.Join(steps, ","), log: log}}, jobCheck("test", "FAILURE", 1)), "ci", "logs", "7", "--json")
	if got.code != output.OK {
		t.Fatalf("got %d %s", got.code, got.stderr)
	}
	assertNoSignature(t, got)
	return decode[[]failedCheckJSON](t, got.stdout)[0].Log
}

// The .log files are trimmed logs of real failed jobs. Each .want file is the
// part of it that has the cause.
func TestCILogsShowsTheCauseInRealLogs(t *testing.T) {
	for _, tt := range []struct {
		name  string
		steps []string
	}{
		{"test", []string{step("Run make check", "failure", "2026-12-19T13:27:53Z", "2026-12-19T13:28:15Z")}},
		{"lint", []string{step("Run make check", "failure", "2026-12-19T13:28:58Z", "2026-12-19T13:29:14Z")}},
		{"compile", []string{step("Run make check", "failure", "2026-12-19T13:29:51Z", "2026-12-19T13:30:03Z")}},
		{"format", []string{step("Run make check", "failure", "2026-12-19T13:43:53Z", "2026-12-19T13:43:58Z")}},
		{"many", []string{step("Run make check", "failure", "2026-12-19T13:43:38Z", "2026-12-19T13:43:58Z")}},
		{"same-second", []string{
			step("tolerated", "success", "2026-12-19T23:40:21Z", "2026-12-19T23:40:21Z"),
			step("first failure", "failure", "2026-12-19T23:40:21Z", "2026-12-19T23:40:22Z"),
			step("second failure", "failure", "2026-12-19T23:40:22Z", "2026-12-19T23:40:22Z"),
			step("Run ./.github/actions/inner", "failure", "2026-12-19T23:40:22Z", "2026-12-19T23:40:22Z"),
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path, err := filepath.Abs(filepath.Join("testdata", "job_logs", tt.name))
			if err != nil {
				t.Fatal(err)
			}
			log, err := os.ReadFile(path + ".log")
			if err != nil {
				t.Fatal(err)
			}

			got := excerptOf(t, string(log), tt.steps...) + "\n"

			if *update {
				writeFile(t, path+".want", got)
			}
			want, err := os.ReadFile(path + ".want")
			if err != nil {
				t.Fatal(err)
			}
			if got != string(want) {
				t.Errorf("got:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func numbered(prefix string, n int) []string {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = fmt.Sprintf("%s%d", prefix, i+1)
	}
	return lines
}

func lines(groups ...[]string) string {
	var all []string
	for _, g := range groups {
		all = append(all, g...)
	}
	return strings.Join(all, "\n")
}

func TestCILogsExcerptRules(t *testing.T) {
	long := strings.Repeat("x", 600)
	for _, tt := range []struct {
		name string
		log  []string
		want string
	}{
		{"no known marker: the last 50 lines without downloads",
			append(numbered("line ", 60), "go: downloading example.com/x v1.0.0"),
			lines(numbered("line ", 60)[10:])},
		{"the failed package stays when it is far from the end",
			append([]string{"FAIL\texample.com/a\t0.1s"}, numbered("ok ", 60)...),
			lines([]string{"FAIL\texample.com/a\t0.1s"}, numbered("ok ", 60)[11:])},
		{"a make target alone does not explain the failure",
			[]string{"prettier: src/a.ts needs formatting", "make: *** [Makefile:3: fmt] Error 1"},
			"prettier: src/a.ts needs formatting\nmake: *** [Makefile:3: fmt] Error 1"},
		{"an error with the three lines before it",
			[]string{"one", "two", "three", "four", "##[error]it broke", "after"},
			"two\nthree\nfour\n##[error]it broke"},
		{"errors next to each other repeat nothing",
			[]string{"one", "##[error]first", "two", "##[error]second"},
			"one\n##[error]first\ntwo\n##[error]second"},
		{"a block keeps 20 lines",
			lineSlice([]string{"--- FAIL: TestX (0.00s)"}, numbered("    detail ", 30), []string{"FAIL\texample.com/a\t0.1s"}),
			lines([]string{"--- FAIL: TestX (0.00s)"}, numbered("    detail ", 18), []string{"... 12 more lines", "FAIL\texample.com/a\t0.1s"})},
		{"a panic with its stack",
			[]string{"noise", "panic: boom", "", "goroutine 7 [running]:", "example.com/a.f()", "\t/src/a.go:3 +0x1", "exit status 2", "", "unrelated", "FAIL\texample.com/a\t0.1s"},
			"panic: boom\n\ngoroutine 7 [running]:\nexample.com/a.f()\n\t/src/a.go:3 +0x1\nexit status 2\nFAIL\texample.com/a\t0.1s"},
		{"a package that does not build",
			[]string{"go test ./...", "# example.com/a [example.com/a.test]", "./a.go:3:2: undefined: f", "ok  \texample.com/b\t0.1s", "FAIL\texample.com/a [build failed]"},
			"# example.com/a [example.com/a.test]\n./a.go:3:2: undefined: f\nFAIL\texample.com/a [build failed]"},
		{"at most 50 lines, with the failed package and make target",
			lineSlice(numbered("##[error]bad ", 80), []string{"FAIL\texample.com/a\t0.1s", "make: *** [Makefile:3: test] Error 1"}),
			lines(numbered("##[error]bad ", 47), []string{"FAIL\texample.com/a\t0.1s", "make: *** [Makefile:3: test] Error 1", "... 33 more lines"})},
		{"long lines are cut", []string{long}, long[:500] + "…"},
		{"escape sequences and control characters go",
			[]string{"\x1b[31mred\x1b[0m \x1b]0;title\x07bell\x07 \x1b]8;;https://evil.example\x1b\\link\x1b]8;;\x1b\\\tend\r"},
			"red bell link\tend"},
		{"a group that a program prints does not hide what came before it",
			[]string{"--- FAIL: TestX (0.00s)", "    x_test.go:1: bad", "##[group]Run more tests", "fine", "##[endgroup]"},
			"--- FAIL: TestX (0.00s)\n    x_test.go:1: bad"},
		{"a step that printed nothing shows its exit code", nil, "##[error]Process completed with exit code 2."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := excerptOf(t, logOf(tt.log...), failedStep); got != tt.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tt.want)
			}
		})
	}
}

func lineSlice(groups ...[]string) []string { return strings.Split(lines(groups...), "\n") }

func TestCILogsReadsStepsOfTheRunnerByTheirTime(t *testing.T) {
	log := "\uFEFF2026-01-01T00:00:01.0000000Z Getting action download info\n" +
		"2026-01-01T00:00:02.0000000Z ##[error]Unable to resolve action\n" +
		"2026-01-01T00:00:09.0000000Z Cleaning up orphan processes\n"

	got := excerptOf(t, log, step("Set up job", "failure", "2026-01-01T00:00:01Z", "2026-01-01T00:00:02Z"))

	if want := "Getting action download info\n##[error]Unable to resolve action"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestCILogsFullIsTheWholeLogWithoutTimestamps(t *testing.T) {
	githubRepo(t)
	api := logsAPI(t, map[int]fakeJob{1: {steps: failedStep, log: "\uFEFF" + logOf("\x1b[31mone\x1b[0m")}}, jobCheck("test", "FAILURE", 1))

	got := run(t, api, "ci", "logs", "7", "--full", "--json", "--jq", ".[0].log")

	want := "##[group]Run make check\nmake check\nshell: /usr/bin/bash -e {0}\n##[endgroup]\none\n" +
		"##[error]Process completed with exit code 2.\nPost job cleanup.\n"
	if got.code != output.OK || got.stdout != want {
		t.Errorf("got %d %q, want %q", got.code, got.stdout, want)
	}
}

func TestCILogsForAPerson(t *testing.T) {
	githubRepo(t)
	api := logsAPI(t, map[int]fakeJob{1: {steps: failedStep, log: logOf("the cause")}},
		jobCheck("test", "FAILURE", 1), checkRun("lint", "IN_PROGRESS", "", false, "2026-01-01T00:00:00Z"))

	got := run(t, api, "ci", "logs", "7")

	want := "--\nname:\ttest\nstate:\tFAILURE\nworkflow:\tCI\nfailed_steps:\tRun make check\n" +
		"details_url:\thttps://github.com/o/r/actions/runs/1/job/1\nnote:\t\n\nthe cause\n--\nchecks still pending: 1\n"
	if got.code != output.OK || got.stdout != want || got.stderr != "" {
		t.Errorf("got %d %q %q, want %q", got.code, got.stdout, got.stderr, want)
	}
	assertNoSecret(t, got)
}

func TestCILogsListsChecksOfOtherServicesWithoutALog(t *testing.T) {
	githubRepo(t)
	api := logsAPI(t, nil, checkRun("codecov", "COMPLETED", "FAILURE", false, "2026-01-01T00:00:00Z"), commitStatus("ci/circleci", "ERROR", false))

	got := run(t, api, "ci", "logs", "7", "--json")

	if got.code != output.OK || got.stderr != "" {
		t.Fatalf("got %d %s", got.code, got.stderr)
	}
	urls := map[string]string{}
	for _, f := range decode[[]failedCheckJSON](t, got.stdout) {
		urls[f.Name+" "+f.State] = f.DetailsURL
		if f.JobID != nil || f.Log != "" || !strings.Contains(f.Note, "external service") {
			t.Errorf("got %+v", f)
		}
	}
	if want := map[string]string{"codecov FAILURE": "https://ci.example/codecov", "ci/circleci ERROR": "https://status.example/ci/circleci"}; !reflect.DeepEqual(urls, want) {
		t.Errorf("got %v, want %v", urls, want)
	}
}

func TestCILogsWithoutAFailedCheck(t *testing.T) {
	passed := checkRun("test", "COMPLETED", "SUCCESS", false, "2026-01-01T00:00:00Z")
	for _, tt := range []struct {
		name     string
		contexts []string
		code     output.ExitCode
		stdout   string
	}{
		{"passed", []string{passed}, output.OK, "no failed checks\n"},
		{"no checks", nil, output.OK, "no failed checks\n"},
		{"still running", []string{passed, checkRun("lint", "QUEUED", "", false, "2026-01-01T00:00:00Z")}, output.Pending, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			api := logsAPI(t, nil, tt.contexts...)

			text := run(t, api, "ci", "logs", "7")
			asJSON := run(t, api, "ci", "logs", "7", "--json")

			if text.code != tt.code || text.stdout != tt.stdout {
				t.Errorf("got %d %q %q", text.code, text.stdout, text.stderr)
			}
			if asJSON.code != tt.code || asJSON.stdout != "[]\n" {
				t.Errorf("with --json got %d %q", asJSON.code, asJSON.stdout)
			}
			if tt.code == output.Pending && !strings.Contains(text.stderr, "ghm wait ci") {
				t.Errorf("stderr = %q, want a hint to wait", text.stderr)
			}
		})
	}
}

func TestCILogsExpired(t *testing.T) {
	githubRepo(t)
	gone := fakeJob{steps: failedStep, logStatus: http.StatusGone}
	checks := []string{jobCheck("old", "FAILURE", 1), jobCheck("new", "FAILURE", 2)}

	all := run(t, logsAPI(t, map[int]fakeJob{1: gone, 2: gone}, checks...), "ci", "logs", "7", "--json")
	some := run(t, logsAPI(t, map[int]fakeJob{1: gone, 2: {steps: failedStep, log: logOf("the cause")}}, checks...), "ci", "logs", "7", "--json")

	if e := jsonError(t, all.stderr); all.code != output.NotFound || e["kind"] != "log_expired" {
		t.Errorf("all expired: got %d %v", all.code, e)
	}
	if rows := decode[[]failedCheckJSON](t, all.stdout); len(rows) != 2 || rows[0].DetailsURL == "" || !strings.Contains(rows[0].Note, "expired") {
		t.Errorf("all expired: got %+v, want both jobs", rows)
	}
	rows := decode[[]failedCheckJSON](t, some.stdout)
	if some.code != output.OK || len(rows) != 2 || rows[0].Note == "" || rows[1].Log != "the cause" {
		t.Errorf("one expired: got %d %+v", some.code, rows)
	}
}

func TestCILogsOfAJobThatRanNoStepShowsItsAnnotations(t *testing.T) {
	const annotations = `{"annotation_level":"failure","message":"Canceling since a higher priority waiting request exists"},{"annotation_level":"warning","message":"unrelated"}`
	for _, tt := range []struct {
		name string
		job  fakeJob
		log  string
	}{
		{"the log host has no log", fakeJob{annotations: annotations}, "Canceling since a higher priority waiting request exists"},
		{"the API has no log", fakeJob{annotations: annotations, logStatus: http.StatusNotFound}, "Canceling since a higher priority waiting request exists"},
		{"no annotations either", fakeJob{}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			api := logsAPI(t, map[int]fakeJob{1: tt.job, 2: {steps: failedStep, log: logOf("the cause")}}, jobCheck("test", "CANCELLED", 1), jobCheck("other", "FAILURE", 2))

			got := run(t, api, "ci", "logs", "7", "--json")

			if got.code != output.OK {
				t.Fatalf("got %d %s", got.code, got.stderr)
			}
			rows := decode[[]failedCheckJSON](t, got.stdout)
			if len(rows) != 2 || rows[0].Log != tt.log || !strings.Contains(rows[0].Note, "no log") || len(rows[0].FailedSteps) != 0 || rows[1].Log != "the cause" {
				t.Errorf("got %+v", rows)
			}
		})
	}
}

func TestCILogsFailsWhenItMayNotReadLogs(t *testing.T) {
	githubRepo(t)
	api := logsAPI(t, map[int]fakeJob{1: {steps: failedStep, logStatus: http.StatusForbidden}}, jobCheck("test", "FAILURE", 1))

	got := run(t, api, "ci", "logs", "7", "--json")

	if e := jsonError(t, got.stderr); got.code != output.Forbidden || e["kind"] != "missing_scope" {
		t.Errorf("got %d %v", got.code, e)
	}
}

func TestCILogsHidesTheLogURLWhenTheDownloadFails(t *testing.T) {
	githubRepo(t)
	api := logsAPI(t, map[int]fakeJob{1: {steps: failedStep, log: "x"}}, jobCheck("test", "FAILURE", 1))
	// The default transport does not trust the log host's certificate.
	api.logHost = nil

	for _, args := range [][]string{{"ci", "logs", "7"}, {"ci", "logs", "7", "--json"}} {
		got := run(t, api, args...)

		if got.code != output.Unexpected || !strings.Contains(got.stderr, "download the log from 127.0.0.1") {
			t.Errorf("got %d %q", got.code, got.stderr)
		}
		assertNoSignature(t, got)
	}
}
