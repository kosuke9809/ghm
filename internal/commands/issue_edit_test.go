package commands_test

import (
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

// fakeIssue is issue 7 of o/r on the server that editableIssue makes.
type fakeIssue struct {
	title, body string
	labels      []string
	// edits is GitHub's count of the body's versions: 0 until the first edit,
	// which adds the original too.
	edits int
	// beforePatch happens on GitHub between ghm's read and its write.
	beforePatch func(*fakeIssue)
	// afterPatch happens on GitHub between ghm's write and its last read.
	afterPatch func(*fakeIssue)
}

func (i *fakeIssue) setBody(body string) {
	if body == i.body {
		return
	}
	if i.edits == 0 {
		i.edits = 1
	}
	i.edits++
	i.body = body
}

func (i *fakeIssue) json() string {
	labels := make([]string, len(i.labels))
	for n, name := range i.labels {
		labels[n] = fmt.Sprintf(`{"name":%s}`, jsonString(name))
	}
	return fmt.Sprintf(`{"id":"I_7","number":7,"title":%s,"body":%s,"state":"OPEN","url":"https://github.com/o/r/issues/7",`+
		`"labels":{"nodes":[%s]},"comments":{"nodes":[]},"userContentEdits":{"totalCount":%d}}`,
		marshal(i.title), marshal(i.body), strings.Join(labels, ","), i.edits)
}

func marshal(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// editableIssue serves i in a repository that has the labels bug, question and
// "help wanted".
func editableIssue(t *testing.T, i *fakeIssue) *fakeREST {
	const issuePath = "/repos/{owner}/{repo}/issues/7"
	return restAPI(t, map[string]route{
		"POST /graphql": func(c restCall) (int, string) {
			if !strings.Contains(c.Body, `"number":7`) {
				return 200, `{"data":{"repository":{"issue":null}},"errors":[{"type":"NOT_FOUND","message":"Could not resolve to an Issue"}]}`
			}
			return 200, data(`{"repository":{"issue":` + i.json() + `}}`)
		},
		"GET /repos/{owner}/{repo}/labels/{name}": func(c restCall) (int, string) {
			name := c.Path[strings.LastIndex(c.Path, "/")+1:]
			if !slices.Contains([]string{"bug", "question", "help wanted"}, name) {
				return 404, `{"message":"Not Found"}`
			}
			return 200, `{"name":` + jsonString(name) + `}`
		},
		"PATCH " + issuePath: func(c restCall) (int, string) {
			if i.beforePatch != nil {
				i.beforePatch(i)
			}
			var change struct{ Title, Body *string }
			if err := json.Unmarshal([]byte(c.Body), &change); err != nil {
				t.Error(err)
			}
			if change.Title != nil {
				i.title = *change.Title
			}
			if change.Body != nil {
				i.setBody(*change.Body)
			}
			if i.afterPatch != nil {
				i.afterPatch(i)
			}
			return 200, `{}`
		},
		"POST " + issuePath + "/labels": func(c restCall) (int, string) {
			var add struct{ Labels []string }
			if err := json.Unmarshal([]byte(c.Body), &add); err != nil {
				t.Error(err)
			}
			i.labels = append(i.labels, add.Labels...)
			return 200, `[]`
		},
		"DELETE " + issuePath + "/labels/{name}": func(c restCall) (int, string) {
			name, _ := url.PathUnescape(c.Path[strings.LastIndex(c.Path, "/")+1:])
			i.labels = slices.DeleteFunc(i.labels, func(l string) bool { return l == name })
			return 200, `[]`
		},
	})
}

func TestIssueEditSendsOnlyWhatDiffers(t *testing.T) {
	githubRepo(t)
	const path = "/repos/o/r/issues/7"
	tests := []struct {
		name string
		args []string
		want []string
	}{
		{"title", []string{"--title", "New"}, []string{`PATCH ` + path + ` {"title":"New"}`}},
		{"title and body in one request", []string{"-t", "New", "-b", "Text"}, []string{`PATCH ` + path + ` {"body":"Text","title":"New"}`}},
		{"an empty body", []string{"--body", ""}, []string{`PATCH ` + path + ` {"body":""}`}},
		{"labels one by one", []string{"--add-label", "bug,help wanted", "--remove-label", "question"},
			[]string{`POST ` + path + `/labels {"labels":["help wanted"]}`, `DELETE ` + path + `/labels/question`}},
		{"all as it is already", []string{"-t", "Old", "-b", "Line 1\nLine 2\n", "--add-label", "BUG", "--remove-label", "wontfix"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := editableIssue(t, &fakeIssue{title: "Old", body: "Line 1\r\nLine 2", labels: []string{"bug", "question"}})

			got := run(t, opts{api: api.Server}, append([]string{"issue", "edit", "7"}, tt.args...)...)

			if got.code != output.OK || got.stdout != "https://github.com/o/r/issues/7\n" {
				t.Errorf("got %d %q %q", got.code, got.stdout, got.stderr)
			}
			if !reflect.DeepEqual(api.Writes(), tt.want) {
				t.Errorf("writes = %q, want %q", api.Writes(), tt.want)
			}
			assertNoSecret(t, got)
		})
	}
}

func TestIssueEditPrintsTheIssueAsItIsAfterwards(t *testing.T) {
	githubRepo(t)
	api := editableIssue(t, &fakeIssue{title: "Old", body: "x"})

	got := run(t, opts{api: api.Server}, "issue", "edit", "https://github.com/o/r/issues/7", "--title", "New", "--add-label", "bug", "--json", "number,title,labels")

	want := map[string]any{"number": 7.0, "title": "New", "labels": []any{map[string]any{"name": "bug"}}}
	i := decode[map[string]any](t, got.stdout)
	for _, l := range i["labels"].([]any) {
		for k := range l.(map[string]any) {
			if k != "name" {
				delete(l.(map[string]any), k)
			}
		}
	}
	if got.code != output.OK || !reflect.DeepEqual(i, want) {
		t.Errorf("got %d %v, want %v", got.code, i, want)
	}
	if log := auditLog(t); len(log) != 1 || log[0]["target"] != "#7" {
		t.Errorf("audit log = %v, want one line for #7", log)
	}
}

func TestIssueEditExpectBodyFile(t *testing.T) {
	someoneElse := func(i *fakeIssue) { i.setBody(i.body + "\nFrom someone else") }
	tests := []struct {
		name  string
		issue fakeIssue
		code  output.ExitCode
		kind  string
		body  string
	}{
		{"the body is still the expected one", fakeIssue{body: "Old\r\ntext"}, output.OK, "", "New\n"},
		{"someone changed it before the read", fakeIssue{body: "Theirs", edits: 2}, output.Unmet, "body_changed", "Theirs"},
		{"the new body is there already", fakeIssue{body: "New", edits: 2}, output.OK, "", "New"},
		{"someone changes it just before the write", fakeIssue{body: "Old\ntext", beforePatch: someoneElse}, output.Unmet, "body_overwritten", "New\n"},
		{"the same, on a body edited before", fakeIssue{body: "Old\ntext", edits: 3, beforePatch: someoneElse}, output.Unmet, "body_overwritten", "New\n"},
		{"someone changes it just after the write", fakeIssue{body: "Old\ntext", edits: 3, afterPatch: someoneElse}, output.OK, "", "New\n\nFrom someone else"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			dir := t.TempDir()
			oldFile, newFile := filepath.Join(dir, "old.md"), filepath.Join(dir, "new.md")
			writeFile(t, oldFile, "Old\ntext\n")
			writeFile(t, newFile, "New\n")
			i := tt.issue
			api := editableIssue(t, &i)

			got := run(t, opts{api: api.Server}, "issue", "edit", "7", "--body-file", newFile, "--expect-body-file", oldFile, "--json")

			if got.code != tt.code {
				t.Errorf("code = %d, want %d: %s", got.code, tt.code, got.stderr)
			}
			if tt.kind != "" {
				if e := jsonError(t, got.stderr); e["kind"] != tt.kind {
					t.Errorf("kind = %v, want %s", e["kind"], tt.kind)
				}
			}
			if i.body != tt.body {
				t.Errorf("the body is %q, want %q", i.body, tt.body)
			}
		})
	}
}

func TestIssueEditRefusals(t *testing.T) {
	githubRepo(t)
	tests := []struct {
		name string
		args []string
		code output.ExitCode
		kind string
	}{
		{"nothing to change", []string{"7"}, output.Usage, "usage"},
		{"an empty title", []string{"7", "--title", " "}, output.Usage, "usage"},
		{"--expect-body-file without a body", []string{"7", "--title", "x", "--expect-body-file", "old.md"}, output.Usage, "usage"},
		{"both bodies from stdin", []string{"7", "--body-file", "-", "--expect-body-file", "-"}, output.Usage, "usage"},
		{"an unknown label", []string{"7", "--title", "x", "--add-label", "bug,tpyo"}, output.NotFound, "label_not_found"},
		{"no such issue", []string{"8", "--title", "x"}, output.NotFound, "not_found"},
		{"a pull request URL", []string{"https://github.com/o/r/pull/7", "--title", "x"}, output.Usage, "usage"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := editableIssue(t, &fakeIssue{title: "Old"})

			got := run(t, opts{api: api.Server}, append([]string{"issue", "edit", "--json"}, tt.args...)...)

			if e := jsonError(t, got.stderr); got.code != tt.code || e["kind"] != tt.kind {
				t.Errorf("got %d %v, want %d %s", got.code, e, tt.code, tt.kind)
			}
			if w := api.Writes(); w != nil {
				t.Errorf("wrote %q", w)
			}
		})
	}
}

func TestIssueEditDryRunWritesNothing(t *testing.T) {
	githubRepo(t)
	api := editableIssue(t, &fakeIssue{title: "Old", labels: []string{"question"}})

	got := run(t, opts{api: api.Server}, "issue", "edit", "7", "--title", "New", "--add-label", "bug", "--remove-label", "question", "--dry-run", "--json")

	plan := decode[struct {
		Operations []struct{ Method, Path string }
	}](t, got.stdout)
	var ops []string
	for _, o := range plan.Operations {
		ops = append(ops, o.Method+" "+o.Path)
	}
	want := []string{"PATCH /repos/o/r/issues/7", "POST /repos/o/r/issues/7/labels", "DELETE /repos/o/r/issues/7/labels/question"}
	if got.code != output.OK || !reflect.DeepEqual(ops, want) {
		t.Errorf("got %d %q, want %q", got.code, ops, want)
	}
	if w := api.Writes(); w != nil {
		t.Errorf("wrote %q", w)
	}
	if log := auditLog(t); len(log) != 0 {
		t.Errorf("audit log = %v", log)
	}
}
