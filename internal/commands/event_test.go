package commands_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/output"
)

// ghListens puts a gh first in PATH whose event listen is script, and returns
// the file that script can keep "$@" in, as ARGS.
func ghListens(t *testing.T, script string) (args string) {
	t.Helper()
	dir := t.TempDir()
	args = filepath.Join(dir, "args")
	script = "#!/bin/sh\nARGS='" + args + "'\n[ \"$3\" = --help ] && exit 0\n" + script
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil { //nolint:gosec // It has to run.
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return args
}

func TestEventListenIsGHs(t *testing.T) {
	args := ghListens(t, `printf '%s\n' "$@" > "$ARGS"; echo '{"id":"1"}'; echo "Listening for events." >&2`)

	got := run(t, opts{}, "event", "listen", "--resource", "https://github.com/o/r/pull/7", "--event", "a,b", "--event", "c", "--follow", "-q", `.id | "x y"`)

	if got.code != output.OK || got.stdout != "{\"id\":\"1\"}\n" || got.stderr != "Listening for events.\n" {
		t.Errorf("got %+v", got)
	}
	ran, err := os.ReadFile(args) //nolint:gosec // The test made the path.
	if want := "event\nlisten\n--event=a,b\n--event=c\n--follow=true\n--jq=.id | \"x y\"\n--resource=https://github.com/o/r/pull/7\n"; err != nil || string(ran) != want {
		t.Errorf("ran gh with\n%s(%v), want\n%s", ran, err, want)
	}
}

func TestEventListenExitsWithGHMsCodes(t *testing.T) {
	for script, want := range map[string]output.ExitCode{
		"echo Timed out >&2; exit 8":     output.Timeout,
		"echo Not logged in >&2; exit 4": output.Unauthorized,
		"echo No such type >&2; exit 1":  output.Unexpected,
	} {
		t.Run(fmt.Sprint(want), func(t *testing.T) {
			ghListens(t, script)

			got := run(t, opts{}, "event", "listen", "--subscription", "x")

			// gh has said what is wrong, so ghm does not say it again.
			if got.code != want || strings.Count(got.stderr, "\n") != 1 {
				t.Errorf("got %d %q, want %d", got.code, got.stderr, want)
			}
		})
	}
}

func TestEventListenNeedsAGHThatCan(t *testing.T) {
	ghListens(t, "")
	t.Setenv("PATH", t.TempDir())

	got := run(t, opts{}, "event", "listen", "--subscription", "x")

	if got.code != output.Unmet || !strings.Contains(got.stderr, "2.105") || !strings.Contains(got.stderr, "ghm wait event") {
		t.Errorf("got %+v", got)
	}
}
