package commands_test

import (
	"bytes"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/kosuke9809/ghm/internal/commands"
)

// What ghm writes away from a terminal is read by agents and scripts, so every
// byte of it is kept in testdata/golden, with a file for each command. run
// records every such run of every test, and TestMain compares them.
const goldenDir = "testdata/golden"

var updateGolden = flag.Bool("update-golden", false, "write "+goldenDir+" from this run")

// goldenRuns are the runs of this process, by command and by test.
var goldenRuns = map[string]map[string][]string{}

func recordGolden(t *testing.T, o opts, args []string, got result) {
	if o.interactive || o.terminal || o.errTerminal {
		return
	}
	cmd := commands.CommandOf(args)
	if goldenRuns[cmd] == nil {
		goldenRuns[cmd] = map[string][]string{}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "$ ghm %s\nexit %d\n", visible(strings.Join(args, " ")), got.code)
	writeStream(&b, "1", got.stdout)
	writeStream(&b, "2", got.stderr)
	goldenRuns[cmd][t.Name()] = append(goldenRuns[cmd][t.Name()], steady(b.String()))
}

// unsteady is what differs from run to run without ghm having changed.
var unsteady = []struct {
	pattern *regexp.Regexp
	steady  string
}{
	// The directories of t.TempDir, on Linux and on macOS.
	{regexp.MustCompile(`(/private)?(/tmp|/var/folders/[^/\s]+/[^/\s]+/T)/Test[^/\s]+/\d+`), "/tmp/test"},
	{regexp.MustCompile(`127\.0\.0\.1:\d+`), "127.0.0.1:0"},
	// go-github says how far a rate limit's reset is by the system clock.
	{regexp.MustCompile(`(rate reset in|rate limit was reset) \d+m\d+s`), "$1 0m00s"},
	// These two go by the version of git.
	{regexp.MustCompile(`git version [^"\n]+`), "git version 2"},
	{regexp.MustCompile(`  fatal: the remote end hung up unexpectedly`), ""},
}

var timestamp = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ`)

func steady(s string) string {
	for _, u := range unsteady {
		s = u.pattern.ReplaceAllString(s, u.steady)
	}
	return timestamp.ReplaceAllStringFunc(s, func(stamp string) string {
		if at, err := time.Parse(time.RFC3339, stamp); err == nil && time.Since(at).Abs() < time.Hour {
			return "<now>"
		}
		return stamp
	})
}

func writeStream(b *strings.Builder, name, s string) {
	for line := range strings.Lines(s) {
		text, whole := strings.CutSuffix(line, "\n")
		fmt.Fprintf(b, "%s| %s\n", name, visible(text))
		if !whole {
			fmt.Fprintf(b, "%s| \\ no newline\n", name)
		}
	}
}

// visible shows what a person reading the file could not see.
func visible(s string) string {
	var b strings.Builder
	for _, r := range strings.ReplaceAll(s, `\u{`, `\u{5c}u{`) {
		if r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
			fmt.Fprintf(&b, `\u{%x}`, r)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func goldenPath(cmd string) string {
	return filepath.Join(goldenDir, strings.ReplaceAll(cmd, " ", "_")+".txt")
}

// readGolden is a golden file by test name.
func readGolden(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	tests := map[string]string{}
	for _, part := range strings.Split("\n"+string(data), "\n=== ")[1:] {
		name, runs, _ := strings.Cut(part, "\n")
		tests[name] = strings.TrimSuffix(runs, "\n")
	}
	return tests, nil
}

// checkGolden compares the runs of this process with the golden files, or
// writes them there. Only a run of every test can tell that one is gone.
func checkGolden(whole bool) error {
	var failures []string
	for _, cmd := range slices.Sorted(maps.Keys(goldenRuns)) {
		path := goldenPath(cmd)
		want, err := readGolden(path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		got := map[string]string{}
		for test, runs := range goldenRuns[cmd] {
			// Some tests go through a map, so the order of their runs says nothing.
			slices.Sort(runs)
			got[test] = strings.TrimSuffix(strings.Join(runs, "\n"), "\n")
		}
		if *updateGolden {
			if !whole {
				for test, runs := range want {
					if _, ran := got[test]; !ran {
						got[test] = runs
					}
				}
			}
			if err := writeGolden(path, got); err != nil {
				return err
			}
			continue
		}
		for _, test := range slices.Sorted(maps.Keys(got)) {
			if got[test] != want[test] {
				failures = append(failures, fmt.Sprintf("%s: %s\n%s", path, test, firstDifference(want[test], got[test])))
			}
		}
		for _, test := range slices.Sorted(maps.Keys(want)) {
			if _, ran := got[test]; whole && !ran {
				failures = append(failures, fmt.Sprintf("%s: %s no longer runs", path, test))
			}
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("%s\n\nThe output away from a terminal is not what %s has. "+
			"If it should change, run `make golden` and review the diff", strings.Join(failures, "\n"), goldenDir)
	}
	return nil
}

func writeGolden(path string, tests map[string]string) error {
	var b bytes.Buffer
	for i, test := range slices.Sorted(maps.Keys(tests)) {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "=== %s\n%s\n", test, tests[test])
	}
	if err := os.MkdirAll(goldenDir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, b.Bytes(), 0o644)
}

func firstDifference(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	i := 0
	for i < len(w) && i < len(g) && w[i] == g[i] {
		i++
	}
	line := func(lines []string) string {
		if i < len(lines) {
			return lines[i]
		}
		return "(end)"
	}
	return fmt.Sprintf("  line %d\n  golden: %s\n  now:    %s", i+1, line(w), line(g))
}

func TestGoldenCoversEveryCommand(t *testing.T) {
	// These two have no test of their own that goes through run.
	run(t, opts{}, "agent-help")
	run(t, opts{}, "skill", "export")

	for _, cmd := range commands.CommandNames() {
		if _, err := os.Stat(goldenPath(cmd)); err != nil && !*updateGolden {
			t.Errorf("ghm %s has no golden output: %v; test it with run, then run `make golden`", cmd, err)
		}
	}
}
