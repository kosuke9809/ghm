package audit_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/kosuke9809/ghm/internal/audit"
)

func stateDir(t *testing.T) string {
	t.Helper()
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	return filepath.Join(state, "ghm")
}

func TestAppendAddsOneLinePerEntryToTheDaysFile(t *testing.T) {
	dir := stateDir(t)
	at := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)

	for _, status := range []int{201, 422} {
		e := audit.Entry{Time: at, Repo: "o/r", Command: []string{"pr", "create", "--title", "a & b"}, Target: "#7",
			Result: audit.Result{Status: status, URL: "https://github.com/o/r/pull/7"}}
		if err := audit.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	if err := audit.Append(audit.Entry{Time: at, Command: []string{"api"}, Error: "not_found"}); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(filepath.Join(dir, "2026-12-19.jsonl"))
	want := `{"time":"2026-12-19T10:00:00Z","repo":"o/r","command":["pr","create","--title","a & b"],"target":"#7","result":{"status":201,"url":"https://github.com/o/r/pull/7"}}` + "\n" +
		`{"time":"2026-12-19T10:00:00Z","repo":"o/r","command":["pr","create","--title","a & b"],"target":"#7","result":{"status":422,"url":"https://github.com/o/r/pull/7"}}` + "\n" +
		`{"time":"2026-12-19T10:00:00Z","command":["api"],"result":{},"error":"not_found"}` + "\n"
	if err != nil || string(got) != want {
		t.Errorf("got %v\n%s\nwant\n%s", err, got, want)
	}
	if info, err := os.Stat(filepath.Join(dir, "2026-12-19.jsonl")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, %v, want 0600", info.Mode().Perm(), err)
	}
}

func TestAppendDeletesDaysMoreThan30DaysOld(t *testing.T) {
	dir := stateDir(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"2026-11-18.jsonl", "2026-11-19.jsonl", "2026-01-01.jsonl", "notes.txt", "old.jsonl"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if err := audit.Append(audit.Entry{Time: time.Date(2026, 12, 19, 23, 0, 0, 0, time.UTC)}); err != nil {
		t.Fatal(err)
	}

	files, _ := os.ReadDir(dir)
	var names []string
	for _, f := range files {
		names = append(names, f.Name())
	}
	if want := []string{"2026-11-19.jsonl", "2026-12-19.jsonl", "notes.txt", "old.jsonl"}; !slices.Equal(names, want) {
		t.Errorf("files = %v, want %v", names, want)
	}
}

func TestDirFallsBackToDotLocalState(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", "")

	got, err := audit.Dir()

	if want := filepath.Join(home, ".local", "state", "ghm"); err != nil || got != want {
		t.Errorf("got %q, %v, want %q", got, err, want)
	}
}
