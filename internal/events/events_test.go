package events_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kosuke9809/ghm/internal/events"
)

// fakeGH puts a gh that is script first in PATH.
func fakeGH(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\n"+script), 0o755); err != nil { //nolint:gosec // It has to run.
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func listen(ctx context.Context) (changes int) {
	events.Listen(ctx, "https://github.com/o/r/pull/7", 9*time.Minute, func() { changes++ })
	return changes
}

func TestListenTellsOfEachEventAndEachStart(t *testing.T) {
	args := filepath.Join(t.TempDir(), "args")
	fakeGH(t, `echo "$*" > '`+args+`'
echo "Listening for events." >&2
echo "Changes made before this point are not reported; read the current state now." >&2
echo '{"type":"com.github.pull_request.review.submitted.v1"}'
echo "Event stream closed, reconnecting." >&2
echo "Listening for events on a new subscription." >&2
echo '{"type":"com.github.pull_request.comment.created.v1"}'
`)

	if got := listen(t.Context()); got != 4 {
		t.Errorf("told of %d changes, want 4", got)
	}
	ran, err := os.ReadFile(args) //nolint:gosec // The test made the path.
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"event listen", "--resource https://github.com/o/r/pull/7", "--follow", "--timeout 9m0s", "com.github.pull_request.comment.created.v1"} {
		if !strings.Contains(string(ran), want) {
			t.Errorf("ran gh %s, want %s in it", ran, want)
		}
	}
}

func TestListenReturnsWhenGHCannotListen(t *testing.T) {
	fakeGH(t, `echo 'unknown command "event" for "gh"' >&2; exit 1`)
	if got := listen(t.Context()); got != 0 {
		t.Errorf("told of %d changes, want none", got)
	}

	t.Setenv("PATH", t.TempDir())
	if got := listen(t.Context()); got != 0 {
		t.Errorf("without gh, told of %d changes, want none", got)
	}
}

func TestListenStopsGHWithItsContext(t *testing.T) {
	// A gh that is a wrapper leaves its child with the pipe when it is killed.
	fakeGH(t, `echo "Listening for events."; sleep 20; :`)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	began := time.Now()

	events.Listen(ctx, "https://github.com/o/r/pull/7", time.Minute, cancel)

	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("took %s to stop", took)
	}
}
