package commands

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/go-github/v93/github"
)

// logLine is a line of a GitHub Actions job log without its timestamp, escape
// sequences and other control characters. A line that had no timestamp has the
// time of the one before it.
type logLine struct {
	at   time.Time
	text string
}

var (
	logStamp = regexp.MustCompile(`^\x{FEFF}?(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d+Z) ?`)
	ansi     = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)?|[@-Z\\^_])`)
)

func parseLog(raw []byte) []logLine {
	var lines []logLine
	var at time.Time
	for text := range strings.Lines(strings.ToValidUTF8(string(raw), "\uFFFD")) {
		if m := logStamp.FindStringSubmatch(text); m != nil {
			text = text[len(m[0]):]
			if t, err := time.Parse(time.RFC3339Nano, m[1]); err == nil {
				at = t
			}
		}
		text = strings.Map(func(r rune) rune {
			if r != '\t' && (unicode.IsControl(r) || r == '\uFEFF') {
				return -1
			}
			return r
		}, ansi.ReplaceAllString(text, ""))
		lines = append(lines, logLine{at, text})
	}
	return lines
}

func textOf(lines []logLine) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l.text
	}
	return out
}

const (
	errorMark = "##[error]"
	// exitMark ends every failed run step and does not say why it failed.
	exitMark  = errorMark + "Process completed with exit code "
	runHeader = "##[group]Run "
	endHeader = "##[endgroup]"
)

// actionHeader is the runHeader of a step that uses an action.
var actionHeader = regexp.MustCompile(`^##\[group\]Run (\S+@\S+|\.{1,2}/\S*|docker://\S+)$`)

// failedParts are the parts of a job's log that its failed steps wrote. The
// log does not name steps, and a step's times are whole seconds, which quick
// steps share. But the runner starts each step, and each step inside a
// composite action, with a header, and ends a failed one with an error. So a
// failed step's parts are those with an error that start within its time.
// Steps of the runner itself, such as "Set up job", have no header, and their
// part is what was logged within their time.
func failedParts(lines []logLine, steps []*github.TaskStep) [][]string {
	headers := runHeaders(lines)
	taken := make([]bool, len(headers))
	var parts [][]string
	for _, step := range steps {
		start, end := step.GetStartedAt().Time, step.GetCompletedAt().Add(time.Second)
		within := func(l logLine) bool { return !l.at.Before(start) && (step.CompletedAt == nil || l.at.Before(end)) }
		found := false
		for i, h := range headers {
			if !within(lines[h.start]) {
				continue
			}
			next := len(lines)
			if i+1 < len(headers) {
				next = headers[i+1].start
			}
			part, failed := upToLastError(lines[h.end:next])
			if failed && !taken[i] {
				parts = append(parts, textOf(part))
			}
			taken[i] = taken[i] || failed
			found = found || failed
		}
		if !found {
			part, _ := upToLastError(slices.DeleteFunc(slices.Clone(lines), func(l logLine) bool { return !within(l) }))
			parts = append(parts, textOf(part))
		}
	}
	return parts
}

// span is the lines from start up to end.
type span struct{ start, end int }

// runHeaders finds the headers with which the runner starts a step. They
// repeat its script, or the inputs of its action. A program can print a group
// that looks like one, but without the shell.
func runHeaders(lines []logLine) []span {
	var headers []span
	for i, l := range lines {
		if !strings.HasPrefix(l.text, runHeader) {
			continue
		}
		n := slices.IndexFunc(lines[i:], func(l logLine) bool { return l.text == endHeader })
		if n < 0 {
			break
		}
		hasShell := slices.ContainsFunc(lines[i:i+n], func(l logLine) bool { return strings.HasPrefix(l.text, "shell: ") })
		if hasShell || actionHeader.MatchString(l.text) {
			headers = append(headers, span{i, i + n + 1})
		}
	}
	return headers
}

// upToLastError drops what follows the last error, such as the cleanup after a
// failed step, and reports whether there was one.
func upToLastError(lines []logLine) ([]logLine, bool) {
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.HasPrefix(lines[i].text, errorMark) {
			return lines[:i+1], true
		}
	}
	return lines, false
}

const (
	maxExcerpt     = 50
	maxBlock       = 20
	maxLineLength  = 500
	errorLeadLines = 3
)

// noise starts the lines that never say why a step failed. The runner puts
// the action lines around each step of a composite action.
var noise = []string{"go: downloading ", exitMark, "##[start-action ", "##[end-action "}

var (
	// goPackage is how the go command starts what it says about a package that
	// does not build.
	goPackage = regexp.MustCompile(`^# \S+( \[\S+\])?$`)
	goResult  = regexp.MustCompile(`^(# |FAIL\b|ok  \t|\?   \t|--- |=== |##\[|make(\[\d+\])?: )`)
)

// excerpt is the part of a failed step's log that says why it failed, in at
// most limit lines: errors with the lines before them, and the blocks in which
// go says that a test failed, something panicked or a package did not build.
// When there are none of these, it is the end of the log. Either way it has
// the lines that name a failed package or make target.
func excerpt(step []string, limit int) []string {
	all := step
	step = slices.DeleteFunc(slices.Clone(all), func(l string) bool {
		return slices.ContainsFunc(noise, func(prefix string) bool { return strings.HasPrefix(l, prefix) })
	})
	if len(step) == 0 {
		return all[max(0, len(all)-1):]
	}
	var picked []string
	explained := false
	for i, next := 0, 0; i < len(step); i = max(i+1, next) {
		from, to := i, i+1
		switch l := step[i]; {
		case strings.HasPrefix(l, errorMark):
			from, explained = max(next, i-errorLeadLines), true
		case strings.HasPrefix(l, "--- FAIL:") || strings.HasPrefix(l, "panic:") || goPackage.MatchString(l):
			to, explained = blockEnd(step, i), true
		case !isResult(l):
			continue
		}
		block := step[from:to]
		if len(block) > maxBlock {
			block = append(slices.Clone(block[:maxBlock-1]), moreLines(len(block)-maxBlock+1))
		}
		picked, next = append(picked, block...), to
	}
	if explained {
		return clip(fit(picked, limit))
	}
	tail := max(0, len(step)-limit)
	results := slices.DeleteFunc(slices.Clone(step[:tail]), func(l string) bool { return !isResult(l) })
	results = results[:min(len(results), limit/2)]
	return clip(append(results, step[tail+len(results):]...))
}

// isResult reports whether l names a package or make target that failed.
func isResult(l string) bool {
	return strings.HasPrefix(l, "FAIL\t") || strings.HasPrefix(l, "make: ***")
}

// fit drops lines over limit from the end, but results last, and then says how
// many.
func fit(lines []string, limit int) []string {
	if len(lines) <= limit {
		return lines
	}
	results := 0
	for _, l := range lines {
		if isResult(l) {
			results = min(results+1, limit/2)
		}
	}
	others := limit - 1 - results
	var out []string
	for _, l := range lines {
		room := &others
		if isResult(l) {
			room = &results
		}
		if *room > 0 {
			out = append(out, l)
			*room--
		}
	}
	return append(out, moreLines(len(lines)-len(out)))
}

func moreLines(n int) string { return fmt.Sprintf("... %d more lines", n) }

// blockEnd is the end of the block that starts at start.
func blockEnd(lines []string, start int) int {
	for i := start + 1; i < len(lines); i++ {
		l := lines[i]
		switch {
		case strings.HasPrefix(lines[start], "--- FAIL:"):
			if !strings.HasPrefix(l, " ") && !strings.HasPrefix(l, "\t") {
				return i
			}
		case l == "" && i+1 < len(lines) && strings.HasPrefix(lines[i+1], "goroutine "):
			// The stack of a panic follows an empty line.
		case l == "" || goResult.MatchString(l):
			return i
		}
	}
	return len(lines)
}

// clip shortens very long lines.
func clip(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		if r := []rune(l); len(r) > maxLineLength {
			l = string(r[:maxLineLength]) + "…"
		}
		out[i] = l
	}
	return out
}
