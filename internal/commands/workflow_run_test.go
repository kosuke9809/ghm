package commands_test

import (
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

const startedRunURL = "https://github.com/o/r/actions/runs/99"

// workflowsAPI serves the workflows of o/r, whose default branch is trunk.
// Only deploy.yml can be
// dispatched; old.yml is a disabled workflow of the same name.
func workflowsAPI(t *testing.T, dispatch route) *fakeREST {
	const deploy = `{"id":7,"name":"Deploy app","path":".github/workflows/deploy.yml","state":"active"}`
	return restAPI(t, map[string]route{
		"GET /repos/o/r": reply(200, `{"default_branch":"trunk"}`),
		"GET /repos/o/r/actions/workflows": reply(200, `{"total_count":4,"workflows":[
			{"id":1,"name":"twin","path":".github/workflows/a.yml","state":"active"},
			{"id":2,"name":"twin","path":".github/workflows/b.yml","state":"active"},
			{"id":4,"name":"Deploy app","path":".github/workflows/old.yml","state":"disabled_manually"},`+deploy+`]}`),
		"POST /repos/o/r/actions/workflows/7/dispatches": dispatch,
	})
}

func started() route {
	return reply(200, `{"workflow_run_id":99,"run_url":"https://api.github.com/repos/o/r/actions/runs/99","html_url":"`+startedRunURL+`"}`)
}

func dispatched(body string) []string {
	return []string{"POST /repos/o/r/actions/workflows/7/dispatches " + body}
}

func TestWorkflowRunFindsTheWorkflow(t *testing.T) {
	githubRepo(t)
	for _, selector := range []string{"deploy.yml", "7", "deploy APP", ".github/workflows/deploy.yml"} {
		t.Run(selector, func(t *testing.T) {
			api := workflowsAPI(t, started())

			got := run(t, opts{api: api.Server}, "workflow", "run", selector)

			if got.code != output.OK || got.stdout != startedRunURL+"\n" || got.stderr != "" {
				t.Errorf("got %d %q %q", got.code, got.stdout, got.stderr)
			}
			if want := dispatched(`{"ref":"trunk","return_run_details":true}`); !reflect.DeepEqual(api.Writes(), want) {
				t.Errorf("writes = %q, want %q", api.Writes(), want)
			}
			assertNoSecret(t, got)
		})
	}
}

func TestWorkflowRunSendsRefAndInputs(t *testing.T) {
	githubRepo(t)
	file := filepath.Join(t.TempDir(), "notes.txt")
	writeFile(t, file, "From a file\n")
	tests := []struct {
		name  string
		args  []string
		stdin string
		want  string
	}{
		{"--ref", []string{"--ref", "v1.2"}, "", `{"ref":"v1.2","return_run_details":true}`},
		{"fields stay strings", []string{"-f", "a=1", "-F", "b=true", "-f", "c=@x", "-f", "d=x=y", "-F", "e="}, "",
			`{"inputs":{"a":"1","b":"true","c":"@x","d":"x=y","e":""},"ref":"trunk","return_run_details":true}`},
		{"--field from a file", []string{"--field", "a=@" + file}, "", `{"inputs":{"a":"From a file\n"},"ref":"trunk","return_run_details":true}`},
		{"--field from stdin", []string{"--field", "a=@-"}, "typed", `{"inputs":{"a":"typed"},"ref":"trunk","return_run_details":true}`},
		{"--json", []string{"--json"}, `{"a":"1","b":"x y"}`, `{"inputs":{"a":"1","b":"x y"},"ref":"trunk","return_run_details":true}`},
		{"--json with no inputs", []string{"--json"}, `{}`, `{"ref":"trunk","return_run_details":true}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := workflowsAPI(t, started())

			got := run(t, opts{api: api.Server, stdin: tt.stdin}, append([]string{"workflow", "run", "deploy.yml"}, tt.args...)...)

			if got.code != output.OK || got.stdout != startedRunURL+"\n" {
				t.Errorf("got %d %q %q", got.code, got.stdout, got.stderr)
			}
			if want := dispatched(tt.want); !reflect.DeepEqual(api.Writes(), want) {
				t.Errorf("writes = %q, want %q", api.Writes(), want)
			}
		})
	}
}

func TestWorkflowRunTakesTheWorkflowAfterJSON(t *testing.T) {
	githubRepo(t)
	api := workflowsAPI(t, started())

	got := run(t, opts{api: api.Server, stdin: `{"a":"1"}`}, "workflow", "run", "--json", "deploy.yml")

	if got.code != output.OK || len(api.Writes()) != 1 {
		t.Errorf("got %d %q, writes %q", got.code, got.stderr, api.Writes())
	}
}

func TestWorkflowRunRejectsItsCommandLineBeforeSending(t *testing.T) {
	githubRepo(t)
	tests := []struct {
		name        string
		args        []string
		stdin       string
		interactive bool
		says        string
	}{
		{"no workflow", []string{"--json"}, "{}", false, "arg"},
		{"--json with fields, as elsewhere in ghm", []string{"deploy.yml", "--json", "url"}, "{}", false, "takes no fields"},
		{"--json=fields", []string{"deploy.yml", "--json=url"}, "{}", false, "--json"},
		{"--jq", []string{"deploy.yml", "--json", "--jq", ".url"}, "{}", false, "--jq"},
		{"--json with nothing on stdin", []string{"deploy.yml", "--json"}, "", false, "stdin"},
		{"--json at a terminal", []string{"deploy.yml", "--json"}, "", true, "terminal"},
		{"--json with null", []string{"deploy.yml", "--json"}, "null", false, "null"},
		{"--json with a list", []string{"deploy.yml", "--json"}, "[]", false, "array"},
		{"--json with a number", []string{"deploy.yml", "--json"}, `{"a":1}`, false, "number"},
		{"--json with a field", []string{"deploy.yml", "--json", "-f", "a=1"}, "{}", false, "raw-field"},
		{"a field without a value", []string{"deploy.yml", "--json=false", "-f", "a"}, "", false, "json"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := workflowsAPI(t, started())

			got := run(t, opts{api: api.Server, stdin: tt.stdin, interactive: tt.interactive}, append([]string{"workflow", "run"}, tt.args...)...)

			e := jsonError(t, got.stderr)
			if message, _ := e["message"].(string); got.code != output.Usage || e["kind"] != "usage" || !strings.Contains(message, tt.says) {
				t.Errorf("got %d %v", got.code, e)
			}
			if calls := api.Calls(); len(calls) != 0 {
				t.Errorf("sent %v, want nothing", calls)
			}
		})
	}
}

func TestWorkflowRunRejectsAFieldWithoutAValue(t *testing.T) {
	githubRepo(t)
	api := workflowsAPI(t, started())

	got := run(t, opts{api: api.Server}, "workflow", "run", "deploy.yml", "-f", "a")

	if got.code != output.Usage || !strings.Contains(got.stderr, `"a"`) || len(api.Calls()) != 0 {
		t.Errorf("got %d %q, calls %v", got.code, got.stderr, api.Calls())
	}
}

func TestWorkflowRunStopsWithoutOneWorkflow(t *testing.T) {
	githubRepo(t)
	tests := []struct {
		selector string
		code     output.ExitCode
		says     []string
	}{
		{"nope.yml", output.NotFound, []string{"o/r", `"nope.yml"`}},
		{"12", output.NotFound, []string{"o/r", `"12"`}},
		{"nope", output.NotFound, []string{"o/r", `"nope"`}},
		{"Twin", output.Usage, []string{`"a.yml"`, `"b.yml"`}},
	}
	for _, tt := range tests {
		t.Run(tt.selector, func(t *testing.T) {
			api := workflowsAPI(t, started())

			got := run(t, opts{api: api.Server}, "workflow", "run", tt.selector)

			if got.code != tt.code {
				t.Errorf("got %d %q, want %d", got.code, got.stderr, tt.code)
			}
			for _, s := range tt.says {
				if !strings.Contains(got.stderr, s) {
					t.Errorf("stderr lacks %s: %q", s, got.stderr)
				}
			}
			if log := auditLog(t); len(api.Writes()) != 0 || len(log) != 0 {
				t.Errorf("sent %v and logged %v, want nothing", api.Writes(), log)
			}
		})
	}
}

func TestWorkflowRunDryRunSendsAndLogsNothing(t *testing.T) {
	githubRepo(t)
	for name, tt := range map[string]struct {
		args  []string
		stdin string
		want  string
	}{
		"text": {[]string{"-f", "a=1"}, "", "POST /repos/o/r/actions/workflows/7/dispatches\n" +
			"{\n  \"inputs\": {\n    \"a\": \"1\"\n  },\n  \"ref\": \"trunk\",\n  \"return_run_details\": true\n}\n"},
		"--json": {[]string{"--json"}, `{"a":"1"}`, `{"operations":[{"method":"POST","path":"/repos/o/r/actions/workflows/7/dispatches",` +
			`"body":{"inputs":{"a":"1"},"ref":"trunk","return_run_details":true}}]}` + "\n"},
	} {
		t.Run(name, func(t *testing.T) {
			api := workflowsAPI(t, started())

			got := run(t, opts{api: api.Server, stdin: tt.stdin}, append([]string{"workflow", "run", "deploy.yml", "--dry-run"}, tt.args...)...)

			if got.code != output.OK || got.stdout != tt.want {
				t.Errorf("got %d %q %q, want %q", got.code, got.stdout, got.stderr, tt.want)
			}
			if log := auditLog(t); len(api.Writes()) != 0 || len(log) != 0 {
				t.Errorf("sent %v and logged %v, want nothing", api.Writes(), log)
			}
		})
	}
}

func TestWorkflowRunIsLogged(t *testing.T) {
	githubRepo(t)
	api := workflowsAPI(t, started())

	run(t, opts{api: api.Server}, "workflow", "run", "Deploy app", "--ref", "feat")

	log := auditLog(t)
	if len(log) != 1 {
		t.Fatalf("audit log has %d lines, want 1", len(log))
	}
	if log[0]["repo"] != "o/r" || log[0]["target"] != "deploy.yml@feat" ||
		!reflect.DeepEqual(log[0]["result"], map[string]any{"status": 200.0, "url": startedRunURL}) {
		t.Errorf("audit line = %v", log[0])
	}
}

func TestWorkflowRunPointsToTheWorkflowWhenGitHubNamesNoRun(t *testing.T) {
	githubRepo(t)
	api := workflowsAPI(t, reply(http.StatusNoContent, ""))

	got := run(t, opts{api: api.Server}, "workflow", "run", "deploy.yml")

	if got.code != output.OK || got.stdout != "" || !strings.Contains(got.stderr, "https://github.com/o/r/actions/workflows/deploy.yml") {
		t.Errorf("got %d %q %q", got.code, got.stdout, got.stderr)
	}
}

func TestWorkflowRunRefusalIsClassifiedAndLogged(t *testing.T) {
	githubRepo(t)
	api := workflowsAPI(t, reply(http.StatusUnprocessableEntity, `{"message":"Workflow does not have 'workflow_dispatch' trigger"}`))

	got := run(t, opts{api: api.Server, stdin: "{}"}, "workflow", "run", "deploy.yml", "--json")

	e := jsonError(t, got.stderr)
	if message, _ := e["message"].(string); got.code != output.Usage || e["kind"] != "validation_failed" || !strings.Contains(message, "'workflow_dispatch' trigger") {
		t.Errorf("got %d %v", got.code, e)
	}
	if log := auditLog(t); len(log) != 1 || log[0]["error"] != "validation_failed" || log[0]["target"] != "deploy.yml@trunk" {
		t.Errorf("audit log = %v", log)
	}
}
