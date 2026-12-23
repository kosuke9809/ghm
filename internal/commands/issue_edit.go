package commands

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

// issueWriteFields are the fields of issue view that say which issue a command
// wrote and what became of it.
var issueWriteFields = tableOf(issueFields, "number", "url", "title", "state", "stateReason", "labels")[:6]

// issueEdit is what issue edit is asked to change. A nil field stays as it is.
type issueEdit struct {
	title, body *string
	// expect is the body that the caller read before it wrote the new one.
	expect            *string
	labels, notLabels []string
}

func newIssueEdit(a *app) *cobra.Command {
	var title, expectFile string
	var edit issueEdit
	cmd := &cobra.Command{
		Use:   "edit {<number> | <url>}",
		Short: "Change an issue's title, body or labels",
		Long: "Change an issue's title, body or labels, and print the issue's URL. What the issue has already is not sent.\n\n" +
			"--body and --body-file replace the whole body, and with it any change that someone made since you read it. To be " +
			"safe, save the body you start from and pass it with --expect-body-file, where the kind of line endings and newlines " +
			"at the end do not count. GitHub cannot compare as it writes, so a " +
			"change in the last moment is lost all the same, but ghm sees it afterwards. The lost text is in the edit history " +
			"of the issue on GitHub.\n\n" +
			"Exits 9 when the body is not the expected one (body_changed, nothing written) or changed just before the write " +
			"(body_overwritten); and 5, before it writes, for a label the repository lacks.",
		Example: "  ghm issue edit 123 --title \"A better title\" --add-label bug --remove-label question\n" +
			"  ghm issue view 123 --json body --jq .body > old.md   # then write new.md from it\n" +
			"  ghm issue edit 123 --body-file new.md --expect-body-file old.md\n" +
			"  ghm issue edit 123 --body-file new.md --dry-run",
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{categoryKey: categoryRemoteWrite},
	}
	out := output.BindObject(cmd, issueWriteFields)
	flags := cmd.Flags()
	flags.StringVarP(&title, "title", "t", "", "Set the new title")
	bodyText := bindBody(cmd, "Set the new body")
	flags.StringVar(&expectFile, "expect-body-file", "", "Write only if the body is still the text in `file`")
	flags.StringSliceVar(&edit.labels, "add-label", nil, "Add labels by `name`")
	flags.StringSliceVar(&edit.notLabels, "remove-label", nil, "Remove labels by `name`")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		r, err := parseIssue(args[0])
		if err != nil {
			return err
		}
		if flags.Changed("title") {
			if strings.TrimSpace(title) == "" {
				return output.UsageError("the title is empty", "pass some text with --title")
			}
			edit.title = &title
		}
		body, given, err := a.flagBody(cmd, bodyText)
		if err != nil {
			return err
		}
		if given {
			edit.body = &body
		}
		if flags.Changed("expect-body-file") {
			if !given || (expectFile == "-" && bodyText.file == "-") {
				return output.UsageError("--expect-body-file needs a new body from somewhere else", "pass --body or --body-file with a file")
			}
			expect, err := a.readFile(expectFile)
			if err != nil {
				return err
			}
			edit.expect = &expect
		}
		if edit.title == nil && edit.body == nil && len(edit.labels) == 0 && len(edit.notLabels) == 0 {
			return output.UsageError("nothing to change", "pass --title, --body, --body-file, --add-label or --remove-label")
		}
		ctx := cmd.Context()
		base, c, err := a.baseClient(ctx, r.base)
		if err != nil {
			return err
		}
		after, err := a.editIssue(ctx, c, base, r.number, edit)
		if err != nil || a.dryRun {
			return err
		}
		if out.JSON() {
			return out.Print(a.io, after)
		}
		fmt.Fprintln(a.io.Out, after.URL)
		return nil
	}
	return cmd
}

// editIssue makes the issue as edit asks and returns it as it is then.
func (a *app) editIssue(ctx context.Context, c *github.Client, base repo.Repo, number int, edit issueEdit) (issue, error) {
	before, err := fetchIssue(ctx, c, base, number)
	if err != nil {
		return issue{}, err
	}
	a.log.Repo = base.String()
	a.logIssue(before)
	fields := map[string]any{}
	if edit.title != nil && *edit.title != before.Title {
		fields["title"] = *edit.title
	}
	// A body that is there already is no conflict, so that a retry of an edit
	// that worked succeeds.
	if edit.body != nil && !sameText(*edit.body, before.Body) {
		if edit.expect != nil && !sameText(*edit.expect, before.Body) {
			return issue{}, &output.Error{Code: output.Unmet, Kind: "body_changed",
				Message: fmt.Sprintf("the body of issue #%d is not the one in --expect-body-file; nothing was written", number),
				Hint:    "read the body again, make your change to it, and pass that one with --expect-body-file",
				Extra:   map[string]any{"number": number, "url": before.URL}}
		}
		fields["body"] = *edit.body
	}
	has := labelNames(before)
	add := without(edit.labels, has)
	remove := without(has, without(has, edit.notLabels))
	if err := checkLabels(ctx, c, base, add); err != nil {
		return issue{}, err
	}
	path := fmt.Sprintf("repos/%s/issues/%d", base, number)
	if len(fields) > 0 {
		if _, err := a.send(ctx, c, request{Method: http.MethodPatch, Path: path, Body: fields}, nil); err != nil {
			return issue{}, err
		}
	}
	if len(add) > 0 {
		if _, err := a.send(ctx, c, request{Method: http.MethodPost, Path: path + "/labels", Body: map[string]any{"labels": add}}, nil); err != nil {
			return issue{}, err
		}
	}
	for _, name := range remove {
		_, err := a.send(ctx, c, request{Method: http.MethodDelete, Path: path + "/labels/" + url.PathEscape(name)}, nil)
		if err != nil && !isStatus(err, http.StatusNotFound) {
			return issue{}, err
		}
	}
	if a.dryRun {
		return before, nil
	}
	after, err := fetchIssue(ctx, c, base, number)
	if err != nil {
		return issue{}, err
	}
	if _, wrote := fields["body"]; wrote && edit.expect != nil && editedBetween(before, after, *edit.body) {
		return issue{}, &output.Error{Code: output.Unmet, Kind: "body_overwritten",
			Message: fmt.Sprintf("the new body of issue #%d is written, but someone else changed the body just before, and that change is lost", number),
			Hint:    "open the issue on GitHub, see the edit history of its body, and add the lost change again",
			Extra:   map[string]any{"number": number, "url": after.URL}}
	}
	return after, nil
}

// editedBetween reports whether someone changed the body after before was read
// and before written replaced it.
func editedBetween(before, after issue, written string) bool {
	edits := after.UserContentEdits.TotalCount - before.UserContentEdits.TotalCount
	if before.UserContentEdits.TotalCount == 0 {
		// The first edit also adds the original to the history.
		edits--
	}
	if !sameText(after.Body, written) {
		// This edit came later.
		edits--
	}
	return edits > 1
}

// sameText compares texts as GitHub shows them: a file ends in a newline that
// the body lacks, and a body written in the browser has CRLF.
func sameText(a, b string) bool {
	normal := func(s string) string { return strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), "\n") }
	return normal(a) == normal(b)
}

func (a *app) logIssue(i issue) {
	a.log.Target, a.log.Result.URL = "#"+strconv.Itoa(i.Number), i.URL
}

func labelNames(i issue) []string {
	names := make([]string, len(i.Labels.Nodes))
	for n, l := range i.Labels.Nodes {
		names[n] = l.Name
	}
	return names
}

// checkLabels fails when base lacks one of names. GitHub would make a new label
// of it, which a typing mistake would leave in the repository.
func checkLabels(ctx context.Context, c *github.Client, base repo.Repo, names []string) error {
	var unknown []string
	for _, name := range names {
		_, _, err := c.Issues.GetLabel(ctx, base.Owner, base.Name, url.PathEscape(name))
		if isStatus(err, http.StatusNotFound) {
			unknown = append(unknown, strconv.Quote(name))
		} else if err != nil {
			return err
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	slices.Sort(unknown)
	return &output.Error{Code: output.NotFound, Kind: "label_not_found",
		Message: fmt.Sprintf("%s has no label %s; nothing was written", base, strings.Join(unknown, ", ")),
		Hint:    fmt.Sprintf("list its labels with `ghm api repos/%s/labels --paginate --jq '.[].name'`", base)}
}
