package live

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

var update = flag.Bool("update-golden", false, "write the screens to testdata instead of comparing them")

const (
	sha    = "85485b4c5d1f0e2a3b4c5d6e7f8091a2b3c4d5e6"
	oldSHA = "c04d5ca1b2c3d4e5f60718293a4b5c6d7e8f9012"
)

var start = time.Date(2026, 12, 22, 15, 12, 51, 0, time.UTC)

func at(seconds int) time.Time { return start.Add(time.Duration(seconds) * time.Second) }

// The jobs are those of run 51092424537 of this repository, whose macOS one
// never got a runner.
func ubuntu(s State) Check {
	c := Check{Workflow: "check", Name: "check (ubuntu-latest)", Link: "u", State: s, Started: at(6)}
	if s.finished() {
		c.Ended = at(211)
	}
	return c
}

func macos(s State) Check {
	c := Check{Workflow: "check", Name: "check (macos-latest)", Link: "m", State: s, Started: at(3)}
	if s.finished() {
		c.Ended = at(540)
	}
	return c
}

var lockLog = Reason{Steps: []string{"Run make check"}, Log: []string{
	"--- FAIL: TestUpdatesOneAfterTheOtherLoseNothing (0.07s)",
	"    stack_test.go:101: another ghm command is changing the stacks: /tmp/TestUpdatesOneAfterTheOtherLoseNothing3154/001/stacks.lock",
	"    stack_test.go:108: got 5 stacks, want 8",
	"FAIL\tgithub.com/kosuke9809/ghm/internal/stack\t0.243s",
	"make: *** [Makefile:22: test] Error 1",
}}

var longLog = func() Reason {
	r := Reason{Steps: []string{"Run make check"}}
	for i := range 50 {
		r.Log = append(r.Log, fmt.Sprintf("line %d of 50", i+1))
	}
	return r
}()

// forty are 40 checks of two workflows, of which failed have failed.
func forty(failed int) []Check {
	var checks []Check
	for i := range 40 {
		c := Check{Workflow: "test", Name: fmt.Sprintf("unit (shard %02d)", i+1), Link: fmt.Sprint(i), State: Passed, Started: at(5 + i%4), Ended: at(60 + 3*i)}
		switch {
		case i%13 == 5 && failed > 0:
			c.State, failed = Failed, failed-1
		case i%5 == 2:
			c.State, c.Ended = Running, time.Time{}
		case i > 36:
			c.State, c.Ended = Queued, time.Time{}
		case i == 30:
			c.State = Skipped
		}
		if i%2 == 1 {
			c.Workflow = "lint"
		}
		checks = append(checks, c)
	}
	return checks
}

const hostile = "\x1b]52;c;ZXZpbA==\x07\x1b[2J\x1b[8m\u009b31m\r\n\b\x7f\u202eevil\u2066 日本語 "

func hostileCheck() Check {
	return Check{Workflow: hostile, Name: hostile + strings.Repeat("long ", 40), State: Failed, Started: at(1), Ended: at(9)}
}

var hostileReason = Reason{Steps: []string{hostile}, Log: []string{hostile, hostile}, Note: hostile}

// screens are the states that a person can find the screen in.
var screens = []struct {
	name   string
	looks  []Look
	now    int
	watch  bool // no deadline, and reasons
	keys   []string
	reason Reason
}{
	{name: "first second"},
	{name: "no checks yet", looks: []Look{{Commit: commit()}}, now: 4},
	{name: "one check", looks: []Look{{Commit: commit(ubuntu(Running))}}, now: 65},
	{name: "one waits for a runner", looks: []Look{{Commit: commit(macos(Queued), ubuntu(Running))}}, now: 65},
	{name: "one has passed", looks: []Look{{Commit: commit(macos(Running), ubuntu(Passed))}}, now: 300},
	{name: "more may appear", looks: []Look{{Commit: commit(ubuntu(Passed)), Settling: true}}, now: 212},
	{name: "GitHub does not answer", looks: []Look{{Commit: commit(ubuntu(Running))}, {Trouble: "502 Bad Gateway"}}, now: 80},
	{name: "GitHub never answered", looks: []Look{{Trouble: "dial tcp: lookup api.github.com: no such host"}}, now: 80},
	{name: "a push replaced the commit", looks: []Look{{Commit: commit(ubuntu(Running)), Before: oldSHA}}, now: 30},
	{name: "40 checks", looks: []Look{{Commit: commit(forty(0)...)}}, now: 200},
	{name: "a failure while others run", looks: []Look{{Commit: commit(macos(Running), ubuntu(Failed))}}, now: 300, watch: true, reason: lockLog},
	{name: "a failure whose log is opened", looks: []Look{{Commit: commit(macos(Running), ubuntu(Failed))}}, now: 300, watch: true, reason: lockLog, keys: []string{"enter"}},
	{name: "a long log scrolled up", looks: []Look{{Commit: commit(macos(Running), ubuntu(Failed))}}, now: 300, watch: true, reason: longLog, keys: []string{"enter", "up", "up"}},
	{name: "a long log", looks: []Look{{Commit: commit(macos(Running), ubuntu(Failed))}}, now: 300, watch: true, reason: longLog},
	{name: "a failure that is still being read", looks: []Look{{Commit: commit(macos(Running), ubuntu(Failed))}}, now: 212, watch: true},
	{name: "the second of 3 failures in 40 checks", looks: []Look{{Commit: commit(forty(3)...)}}, now: 200, watch: true, reason: lockLog, keys: []string{"down"}},
	{name: "hostile text", looks: []Look{{Commit: commit(hostileCheck()), Trouble: ""}, {Trouble: hostile}}, now: 20, watch: true, reason: hostileReason},
}

func commit(checks ...Check) Commit { return Commit{Subject: "#182", SHA: sha, Checks: checks} }

func modelOf(i int) *model {
	s := screens[i]
	m := &model{Screen: Screen{Now: func() time.Time { return at(s.now) }}, stop: func() {}, reasons: map[string]*Reason{}, width: 80, height: 24}
	if s.watch {
		m.Reason = func(context.Context, Check) Reason { return s.reason }
	} else {
		m.Deadline = at(540)
	}
	for _, l := range s.looks {
		m.Update(l)
	}
	if s.reason.Log != nil {
		for key := range m.reasons {
			m.Update(reasonMsg{key, s.reason})
		}
	}
	for _, key := range s.keys {
		m.press(key)
	}
	return m
}

func TestScreens(t *testing.T) {
	for i, s := range screens {
		t.Run(s.name, func(t *testing.T) {
			var got strings.Builder
			for _, size := range [][2]int{{80, 24}, {40, 12}} {
				m := modelOf(i)
				m.width, m.height = size[0], size[1]
				frame := ansi.Strip(m.frame())
				requireFits(t, frame, size[0], size[1])
				requireHarmless(t, frame)
				fmt.Fprintf(&got, "== %d x %d\n%s\n", size[0], size[1], frame)
			}
			golden(t, "screen "+s.name, got.String())
		})
	}
}

func TestScreensFitAnyTerminal(t *testing.T) {
	for i, s := range screens {
		for width := 1; width <= 120; width += 7 {
			for height := 1; height <= 40; height += 3 {
				m := modelOf(i)
				m.width, m.height = width, height
				m.back = 99
				t.Run(s.name, func(t *testing.T) { requireFits(t, ansi.Strip(m.frame()), width, height) })
			}
		}
	}
}

func requireFits(t *testing.T, frame string, width, height int) {
	t.Helper()
	lines := strings.Split(frame, "\n")
	if len(lines) > height {
		t.Errorf("%d lines in a terminal of %d", len(lines), height)
	}
	for _, line := range lines {
		if ansi.StringWidth(line) > width {
			t.Errorf("wider than %d: %q", width, line)
		}
	}
}

func requireHarmless(t *testing.T, seen string) {
	t.Helper()
	for _, r := range seen {
		if r != '\n' && unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			t.Fatalf("%U would reach the terminal in %q", r, seen)
		}
	}
}

var logsAndRerun = []Step{{"ghm ci logs 182", "Show more of the log"}, {"ghm ci rerun 182", "Run the failed checks again"}}

func TestResults(t *testing.T) {
	reasons := map[string]Reason{"u": lockLog, "5": lockLog, "18": {Note: "the log has expired"}, "31": {Steps: []string{"Set up job"}, Log: []string{"The runner lost its connection."}}}
	again := []Step{{"ghm wait ci 182 --timeout 9m", "Keep waiting"}}
	for _, tt := range []struct {
		name string
		Result
	}{
		{"passed", Result{Commit: commit(ubuntu(Passed), macos(Passed)), Passed: true}},
		{"passed with one skipped", Result{Commit: commit(ubuntu(Passed), macos(Skipped)), Passed: true}},
		{"passed although a job failed", Result{Commit: commit(ubuntu(Failed), macos(Passed)), Passed: true, Reasons: reasons}},
		{"no checks", Result{Commit: commit(), Passed: true}},
		{"failed while another waits", Result{Commit: commit(macos(Queued), ubuntu(Failed)), Reasons: reasons, Next: logsAndRerun[:1]}},
		{"3 of 40 failed", Result{Commit: commit(forty(3)...), Reasons: reasons, Next: logsAndRerun}},
		{"cancelled", Result{Commit: commit(ubuntu(Cancelled)), Next: logsAndRerun}},
		{"timed out", Result{Commit: commit(macos(Queued), ubuntu(Passed)), End: TimedOut, Next: again}},
		{"interrupted", Result{Commit: commit(macos(Running), ubuntu(Running)), End: Interrupted, Next: again}},
		{"interrupted at once", Result{End: Interrupted, Next: again}},
		{"hostile text", Result{Commit: commit(hostileCheck()), Reasons: map[string]Reason{"": hostileReason}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.Lines(at(300), false)
			requireHarmless(t, got)
			golden(t, "result "+tt.name, got)
			if ansi.Strip(tt.Lines(at(300), true)) != got {
				t.Error("color changes the text")
			}
		})
	}
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", strings.ReplaceAll(name, " ", "_")+".txt")
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, []byte(got)) {
		t.Errorf("%s changed; `make golden` accepts it\n--- want\n%s--- got\n%s", path, want, got)
	}
}
