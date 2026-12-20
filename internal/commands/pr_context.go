package commands

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

// The limits of each part of pr context.
const (
	maxBodyLength     = 4000
	maxFiles          = 100
	maxDiffLines      = 1000
	maxThreads        = 20
	maxThreadComments = 5
	maxCommentLength  = 1000
	maxFailures       = 10
	maxConflicts      = 50
)

// prContext is what it takes to fix a pull request, each part up to a limit.
type prContext struct {
	pr *github.PullRequest
	// head is the commit that checks and failures are about, and
	// mergeableState GitHub's answer for that commit.
	head, mergeableState string
	checks               checkCounts
	body                 string
	files                []changedFile
	diff                 string
	conflicts            conflictList
	comments             []contextThread
	failures             []failure
	truncated            []truncation
}

// checkCounts prints as how many checks are in each bucket.
type checkCounts []ciCheck

func (c checkCounts) String() string               { return summary(c) }
func (c checkCounts) MarshalJSON() ([]byte, error) { return json.Marshal(countBuckets(c)) }

// conflictList is nil when it is not known which files conflict.
type conflictList []string

func (l conflictList) String() string {
	switch {
	case l == nil:
		return "unknown"
	case len(l) == 0:
		return "none"
	}
	return strings.Join(l, ", ")
}

type changedFile struct {
	Path         string `json:"path"`
	PreviousPath string `json:"previous_path,omitempty"`
	Status       string `json:"status"`
	Additions    int    `json:"additions"`
	Deletions    int    `json:"deletions"`
}

// contextThread is a reviewThread without what its comments repeat.
type contextThread struct {
	ID         string          `json:"id"`
	Path       string          `json:"path"`
	Line       *int            `json:"line"`
	IsOutdated bool            `json:"isOutdated"`
	Comments   []threadComment `json:"comments"`
}

// failure is one way in which checks failed, and the checks that did.
type failure struct {
	Checks []failedCheckRef `json:"checks"`
	Steps  stepNames        `json:"failed_steps"`
	Note   string           `json:"note"`
	Log    string           `json:"log"`
}

type failedCheckRef struct {
	Name       string `json:"name"`
	State      string `json:"state"`
	DetailsURL string `json:"details_url"`
}

// truncation names a part that is not whole, by its JSON field, and the
// command that gives all of it.
type truncation struct {
	Part    string `json:"part"`
	Command string `json:"command"`
}

var prContextFields = []output.Field[prContext]{
	{Name: "number", Table: true, Get: func(c prContext) any { return c.pr.GetNumber() }},
	{Name: "title", Table: true, Get: func(c prContext) any { return c.pr.GetTitle() }},
	{Name: "state", Table: true, Get: func(c prContext) any { return c.state() }},
	{Name: "url", Table: true, Get: func(c prContext) any { return c.pr.GetHTMLURL() }},
	{Name: "base", Table: true, Get: func(c prContext) any { return c.pr.GetBase().GetRef() }},
	{Name: "head", Table: true, Get: func(c prContext) any { return c.pr.GetHead().GetRef() }},
	{Name: "head_sha", Table: true, Get: func(c prContext) any { return c.head }},
	{Name: "mergeable_state", Table: true, Get: func(c prContext) any { return c.mergeableState }},
	{Name: "conflicts", Table: true, Get: func(c prContext) any { return c.conflicts }},
	{Name: "checks", Table: true, Get: func(c prContext) any { return c.checks }},
	{Name: "body", Get: func(c prContext) any { return c.body }},
	{Name: "changed_files", Table: true, Get: func(c prContext) any { return c.pr.GetChangedFiles() }},
	{Name: "files", Get: func(c prContext) any { return c.files }},
	{Name: "diff", Get: func(c prContext) any { return c.diff }},
	{Name: "comments", Get: func(c prContext) any { return c.comments }},
	{Name: "failures", Get: func(c prContext) any { return c.failures }},
	{Name: "truncated", Get: func(c prContext) any { return c.truncated }},
}

func (c prContext) state() string {
	if c.pr.GetMerged() {
		return "merged"
	}
	return c.pr.GetState()
}

func newPRContext(a *app) *cobra.Command {
	var diff bool
	var logLines int
	cmd := &cobra.Command{
		Use:   "context [<number> | <url> | <branch>]",
		Short: "Show all it takes to fix a pull request, in one bounded result",
		Long: "Show a pull request's description, changed files, conflicting files, unresolved review comments, and why its " +
			"checks failed, as `ghm ci logs` tells it. Checks that failed in the same way, such as the jobs of a matrix, share one " +
			"excerpt. head_sha is the commit that the checks ran on. Without an argument, use the pull request whose head is the " +
			"current branch.\n\n" +
			fmt.Sprintf("Each part has a limit: %d characters of description, %d files, %d lines of diff with --diff, %d conflicting files, "+
				"%d review threads of %d comments of %d characters, and %d failures of --log-lines lines. truncated names each part that is "+
				"not whole, and the command that gives all of it.\n\n",
				maxBodyLength, maxFiles, maxDiffLines, maxConflicts, maxThreads, maxThreadComments, maxCommentLength, maxFailures) +
			"GitHub says that there are conflicts, but not where. ghm finds the files with the git repository it runs in when that has " +
			"both commits, without changing it or fetching. Otherwise conflicts is null, and truncated has the command that shows them.\n\n" +
			"Exits 0 whatever state the pull request is in.",
		Example: "  ghm pr context --json\n" +
			"  ghm pr context 123\n" +
			"  ghm pr context 123 --diff --json\n" +
			"  ghm pr context 123 --json head_sha,failures,truncated\n" +
			"  ghm pr context --json --jq '.failures[] | .checks[0].name, .log'",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	out := output.BindObject(cmd, prContextFields)
	cmd.Flags().BoolVar(&diff, "diff", false, "Include the diff")
	cmd.Flags().IntVar(&logLines, "log-lines", maxExcerpt, "Maximum number of log lines for each failure")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if logLines < 1 {
			return output.UsageError(fmt.Sprintf("invalid --log-lines %d", logLines), "use a number of 1 or more")
		}
		ctx := cmd.Context()
		t, err := a.resolvePR(ctx, optionalArg(args))
		if err != nil {
			return err
		}
		c, err := a.prContext(ctx, t, diff, logLines)
		if err != nil {
			return err
		}
		if err := out.Print(a.io, c); err != nil || out.JSON() {
			return err
		}
		a.printPRContext(c)
		return nil
	}
	return cmd
}

func (a *app) prContext(ctx context.Context, t prTarget, diff bool, logLines int) (prContext, error) {
	var c prContext
	var err error
	getPR := func() error {
		c.pr, _, err = t.client.PullRequests.Get(ctx, t.base.Owner, t.base.Name, t.number)
		return err
	}
	if err := getPR(); err != nil {
		return c, err
	}
	head, contexts, err := t.headChecks(ctx)
	if err != nil {
		return c, err
	}
	c.head, c.checks = head, ciChecks(contexts, false)
	failed, err := a.failedChecks(ctx, t.client, c.checks, logLines)
	if err != nil {
		return c, err
	}
	threads, err := t.reviewThreads(ctx, false)
	if err != nil {
		return c, err
	}
	// GitHub works out the state only once it is asked for, and for a moment
	// after a push REST still has the commit before it.
	if c.pr.GetState() == "open" && (c.pr.GetMergeableState() == "unknown" || c.pr.GetHead().GetSHA() != head) {
		if err := getPR(); err != nil {
			return c, err
		}
	}
	if c.mergeableState = c.pr.GetMergeableState(); c.pr.GetHead().GetSHA() != head {
		c.mergeableState = "unknown"
	}
	files, _, err := t.client.PullRequests.ListFiles(ctx, t.base.Owner, t.base.Name, t.number, &github.ListOptions{PerPage: maxFiles})
	if err != nil {
		return c, err
	}

	c.truncated = []truncation{}
	partial := func(cut bool, part, command string) {
		if cut {
			c.truncated = append(c.truncated, truncation{part, command})
		}
	}
	pull := fmt.Sprintf("repos/%s/pulls/%d", t.base, t.number)
	pr := fmt.Sprintf("%d -R %s", t.number, t.base)

	var cut bool
	c.body, cut = shorten(c.pr.GetBody(), maxBodyLength)
	partial(cut, "body", "ghm pr view "+pr+" --json body --jq .body")

	c.files = changedFiles(files)
	partial(c.pr.GetChangedFiles() > len(files), "files",
		"ghm api "+pull+`/files --paginate --jq '.[] | "\(.status) +\(.additions) -\(.deletions) \(.filename)"'`)

	cut = true
	if diff {
		c.diff, cut = unifiedDiff(files)
		cut = cut || c.pr.GetChangedFiles() > len(files)
	}
	partial(cut, "diff", "ghm api "+pull+` -H "Accept: application/vnd.github.diff"`)

	var command string
	if c.conflicts, command, err = t.conflicts(ctx, c.pr, head, c.mergeableState); err != nil {
		return c, err
	}
	partial(c.conflicts == nil || len(c.conflicts) > maxConflicts, "conflicts", command)
	c.conflicts = c.conflicts[:min(len(c.conflicts), maxConflicts)]

	c.comments, cut = contextThreads(threads)
	partial(cut, "comments", "ghm review comments "+pr+" --json")

	c.failures = groupFailures(failed)
	hasLog := slices.ContainsFunc(failed, func(f failedCheck) bool { return len(f.log) > 0 })
	partial(hasLog || len(c.failures) > maxFailures, "failures", "ghm ci logs "+pr+" --full")
	c.failures = c.failures[:min(len(c.failures), maxFailures)]
	return c, nil
}

// shorten cuts s to n characters, and reports whether it did.
func shorten(s string, n int) (string, bool) {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…", true
	}
	return s, false
}

func changedFiles(files []*github.CommitFile) []changedFile {
	out := make([]changedFile, len(files))
	for i, f := range files {
		out[i] = changedFile{f.GetFilename(), f.GetPreviousFilename(), f.GetStatus(), f.GetAdditions(), f.GetDeletions()}
	}
	return out
}

// unifiedDiff joins the files' patches, and reports whether something is
// missing. GitHub gives no patch for a binary or very large file.
func unifiedDiff(files []*github.CommitFile) (diff string, cut bool) {
	var lines []string
	for _, f := range files {
		lines = append(lines, fmt.Sprintf("diff --git a/%s b/%s", cmp.Or(f.GetPreviousFilename(), f.GetFilename()), f.GetFilename()))
		switch {
		case f.GetPatch() != "":
			lines = append(lines, strings.Split(f.GetPatch(), "\n")...)
		case f.GetStatus() != "renamed":
			lines, cut = append(lines, "(GitHub gives no patch for this file)"), true
		}
	}
	if len(lines) > maxDiffLines {
		lines, cut = append(lines[:maxDiffLines-1], moreLines(len(lines)-maxDiffLines+1)), true
	}
	clipped := clip(lines)
	return strings.Join(clipped, "\n"), cut || !slices.Equal(clipped, lines)
}

// conflicts lists the files of pr that conflict with the tip of its base, or
// nil when that is not known, and the command that shows them.
func (t prTarget) conflicts(ctx context.Context, pr *github.PullRequest, head, state string) (conflictList, string, error) {
	if state != "dirty" && (state != "unknown" || pr.GetState() != "open") {
		return conflictList{}, "", nil
	}
	base := pr.GetBase().GetSHA()
	tip, _, err := t.client.Git.GetRef(ctx, t.base.Owner, t.base.Name, "heads/"+pr.GetBase().GetRef())
	switch {
	case err == nil:
		base = tip.GetObject().GetSHA()
	case !isStatus(err, http.StatusNotFound):
		return nil, "", err
	}
	command := fmt.Sprintf("git fetch https://github.com/%s %s %s && git merge-tree --write-tree --name-only --no-messages %[2]s %[3]s", t.base, base, head)
	files, ok := repo.Conflicts(ctx, base, head)
	if !ok || (state == "dirty" && len(files) == 0) {
		return nil, command, nil
	}
	return append(conflictList{}, files...), command, nil
}

// contextThreads cuts threads to their limits, and reports whether it cut
// something. Of a long thread, it keeps the first comment and the latest.
func contextThreads(threads []reviewThread) (out []contextThread, cut bool) {
	out = []contextThread{}
	for _, t := range threads[:min(len(threads), maxThreads)] {
		comments := slices.Clone(t.Comments.Nodes)
		if n := len(comments); n > maxThreadComments {
			comments, cut = slices.Delete(comments, 1, n-maxThreadComments+1), true
		}
		for i := range comments {
			body, short := shorten(comments[i].Body, maxCommentLength)
			comments[i].Body, cut = body, cut || short
		}
		out = append(out, contextThread{t.ID, t.Path, t.Line, t.IsOutdated, comments})
	}
	return out, cut || len(threads) > maxThreads
}

// varying matches what differs between two runs of the same failure: how long
// it took, and where GNU make, but not the make of macOS, says the rule is.
var varying = regexp.MustCompile(`\b\d+\.\d+s\b|^make: \*\*\* \[([^\]]*: )?`)

// groupFailures puts checks that failed in the same way together, with those
// that were only cancelled last.
func groupFailures(failed []failedCheck) []failure {
	failed = slices.Clone(failed)
	slices.SortStableFunc(failed, func(a, b failedCheck) int { return strings.Compare(b.Bucket, a.Bucket) })
	failures := []failure{}
	seen := map[string]int{}
	for _, f := range failed {
		check := failedCheckRef{f.Name, f.State, f.Link}
		key := f.steps.String()
		for _, l := range f.log {
			key += "\n" + varying.ReplaceAllString(l, "")
		}
		if i, ok := seen[key]; ok && len(f.log) > 0 {
			failures[i].Checks = append(failures[i].Checks, check)
			continue
		}
		seen[key] = len(failures)
		failures = append(failures, failure{[]failedCheckRef{check}, f.steps, f.note, strings.Join(f.log, "\n")})
	}
	return failures
}

func (a *app) printPRContext(c prContext) {
	w := a.io.Out
	fmt.Fprintf(w, "--\n%s\n--\n", c.body)
	for _, f := range c.files {
		fmt.Fprintf(w, "%s\t+%d -%d\t%s\n", f.Status, f.Additions, f.Deletions, f.Path)
	}
	if c.diff != "" {
		fmt.Fprintf(w, "--\n%s\n", c.diff)
	}
	for _, t := range c.comments {
		line := ""
		if t.Line != nil {
			line = fmt.Sprintf(":%d", *t.Line)
		}
		fmt.Fprintf(w, "--\nunresolved:\t%s%s\n", t.Path, line)
		for _, m := range t.Comments {
			fmt.Fprintf(w, "%s\t%s\n%s\n", m.Author, m.URL, m.Body)
		}
	}
	for _, f := range c.failures {
		fmt.Fprintln(w, "--")
		for _, check := range f.Checks {
			fmt.Fprintf(w, "failed:\t%s\t%s\t%s\n", check.Name, check.State, check.DetailsURL)
		}
		fmt.Fprintf(w, "failed_steps:\t%s\n", f.Steps)
		if f.Note != "" {
			fmt.Fprintf(w, "note:\t%s\n", f.Note)
		}
		if f.Log != "" {
			fmt.Fprintf(w, "\n%s\n", f.Log)
		}
	}
	for i, t := range c.truncated {
		if i == 0 {
			fmt.Fprintln(w, "--")
		}
		fmt.Fprintf(w, "truncated:\t%s\t%s\n", t.Part, t.Command)
	}
}
