package commands

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/output"
)

// issueCommentFields have the names and values of the comments that
// issue view --json comments prints.
var issueCommentFields = []output.Field[*github.IssueComment]{
	{Name: "id", Get: func(c *github.IssueComment) any { return c.GetNodeID() }},
	{Name: "url", Get: func(c *github.IssueComment) any { return c.GetHTMLURL() }},
	{Name: "author", Get: func(c *github.IssueComment) any { return login{c.GetUser().GetLogin()} }},
	{Name: "body", Get: func(c *github.IssueComment) any { return c.GetBody() }},
	{Name: "createdAt", Get: func(c *github.IssueComment) any { return c.GetCreatedAt() }},
}

func newIssueComment(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "comment {<number> | <url>}",
		Short: "Add a comment to an issue or pull request",
		Long: "Add a comment to an issue, or to the conversation of a pull request, and print the comment's URL. " +
			"To answer a review comment, use `ghm review comments` to find its thread.\n\n" +
			"Without --body or --body-file, ask for one line of text at the terminal. Without a terminal, exit 2.\n\n" +
			"Each run adds a comment, even when the same text is there already.",
		Example: "  ghm issue comment 123 --body \"Fixed in v1.2\"\n" +
			"  ghm issue comment 123 --body-file notes.md\n" +
			"  git log -1 --format=%B | ghm issue comment 123 --body-file -\n" +
			"  ghm issue comment https://github.com/owner/repo/pull/123 --body \"Rebased\" --json url\n" +
			"  ghm issue comment 123 --body \"Fixed in v1.2\" --dry-run",
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{categoryKey: categoryRemoteWrite},
	}
	out := output.BindObject(cmd, issueCommentFields)
	flags := bindBody(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		r, ok, err := parseRef(args[0], "pull")
		if err != nil && !ok {
			r, ok, err = parseRef(args[0], "issues")
		}
		if err != nil {
			return err
		}
		if !ok {
			return output.UsageError(fmt.Sprintf("%q is not an issue or pull request number or URL", args[0]),
				"pass a number, or a URL such as https://github.com/OWNER/REPO/issues/123")
		}
		body, err := a.commentBody(cmd, flags)
		if err != nil {
			return err
		}
		ctx := cmd.Context()
		base, c, err := a.baseClient(ctx, r.base)
		if err != nil {
			return err
		}
		a.log.Repo, a.log.Target = base.String(), "#"+strconv.Itoa(r.number)
		var posted github.IssueComment
		if _, err := a.send(ctx, c, request{Method: http.MethodPost,
			Path: fmt.Sprintf("repos/%s/issues/%d/comments", base, r.number),
			Body: map[string]any{"body": body}}, &posted); err != nil || a.dryRun {
			return err
		}
		a.log.Result.URL = posted.GetHTMLURL()
		if out.JSON() {
			return out.Print(a.io, &posted)
		}
		fmt.Fprintln(a.io.Out, posted.GetHTMLURL())
		return nil
	}
	return cmd
}
