package commands_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

const (
	searchedCode = `{"name":"run.go","path":"cmd/run.go","sha":"abc","html_url":"https://github.com/o/r/blob/def/cmd/run.go",` +
		`"repository":{"node_id":"R_1","name":"r","full_name":"o/r","private":false,"fork":true,"html_url":"https://github.com/o/r"},` +
		`"text_matches":[{"object_type":"FileContent","property":"content","fragment":"func run() {\n\tpanic(\"a\")\t// why\n}\n\tdefer panic(\"b\")",` +
		`"matches":[{"text":"panic","indices":[14,19]},{"text":"panic","indices":[40,45]}]}]}`
	// GitHub sends a fragment without matches when only qualifiers matched.
	searchedFile = `{"name":"go.mod","path":"go.mod","sha":"fed","html_url":"https://github.com/o/r/blob/def/go.mod",` +
		`"repository":{"node_id":"R_1","name":"r","full_name":"o/r","private":false,"fork":true,"html_url":"https://github.com/o/r"},` +
		`"text_matches":[{"object_type":"FileContent","property":"content","fragment":"module m","matches":[]}]}`
)

func TestSearchCodeJSONHasGHShapes(t *testing.T) {
	outsideGit(t)
	api := searchAPI(t, 2, searchedCode, searchedFile)

	got := run(t, opts{api: api.Server}, "search", "code", "panic", "--json")

	repository := map[string]any{"id": "R_1", "isFork": true, "isPrivate": false, "nameWithOwner": "o/r", "url": "https://github.com/o/r"}
	want := []any{
		map[string]any{
			"path": "cmd/run.go", "sha": "abc", "url": "https://github.com/o/r/blob/def/cmd/run.go", "repository": repository,
			"textMatches": []any{map[string]any{
				"type": "FileContent", "property": "content", "fragment": "func run() {\n\tpanic(\"a\")\t// why\n}\n\tdefer panic(\"b\")",
				"matches": []any{
					map[string]any{"text": "panic", "indices": []any{14.0, 19.0}},
					map[string]any{"text": "panic", "indices": []any{40.0, 45.0}},
				},
			}},
		},
		map[string]any{
			"path": "go.mod", "sha": "fed", "url": "https://github.com/o/r/blob/def/go.mod", "repository": repository,
			"textMatches": []any{map[string]any{"type": "FileContent", "property": "content", "fragment": "module m", "matches": []any{}}},
		},
	}
	if rows := decode[[]any](t, got.stdout); got.code != output.OK || !reflect.DeepEqual(rows, want) {
		t.Errorf("got  %v\nwant %v", rows, want)
	}
	if accept := api.Calls()[0].Header.Get("Accept"); !strings.Contains(accept, "text-match") {
		t.Errorf("Accept = %q, so GitHub sends no text matches", accept)
	}
	assertNoSecret(t, got)
}

func TestSearchCodePrintsEachLineThatMatched(t *testing.T) {
	outsideGit(t)
	api := searchAPI(t, 2, searchedCode, searchedFile)

	got := run(t, opts{api: api.Server}, "search", "code", "panic")

	var rows []string
	for line := range strings.Lines(got.stdout) {
		rows = append(rows, strings.Join(strings.Fields(line), " "))
	}
	want := []string{"REPOSITORY PATH MATCH", `o/r cmd/run.go panic("a") // why`, `o/r cmd/run.go defer panic("b")`, "o/r go.mod"}
	if !slices.Equal(rows, want) {
		t.Errorf("got  %q\nwant %q", rows, want)
	}
}
