package commands

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
)

// reviewKind is one kind of review a person can submit.
type reviewKind struct {
	flag, short, usage string
	// event is the kind as GitHub's API names it.
	event string
	// done says what such a review did to the pull request that follows.
	done string
	// needsBody is set when GitHub refuses the kind without text, and
	// notOwn when it refuses it from the pull request's author.
	needsBody, notOwn bool
}

var reviewKinds = []reviewKind{
	{flag: "approve", short: "a", usage: "Approve the pull request", event: "APPROVE", done: "approved", notOwn: true},
	{flag: "request-changes", short: "r", usage: "Request changes on the pull request", event: "REQUEST_CHANGES", done: "requested changes on",
		needsBody: true, notOwn: true},
	{flag: "comment", short: "c", usage: "Comment on the pull request", event: "COMMENT", done: "commented on", needsBody: true},
}

// submittedReviewFields have the names and shapes of gh's pr view --json
// reviews.
var submittedReviewFields = []output.Field[*github.PullRequestReview]{
	{Name: "id", Get: func(r *github.PullRequestReview) any { return r.GetNodeID() }},
	{Name: "url", Get: func(r *github.PullRequestReview) any { return r.GetHTMLURL() }},
	{Name: "author", Get: func(r *github.PullRequestReview) any { return login{r.GetUser().GetLogin()} }},
	{Name: "state", Get: func(r *github.PullRequestReview) any { return r.GetState() }},
	{Name: "body", Get: func(r *github.PullRequestReview) any { return r.GetBody() }},
	{Name: "submittedAt", Get: func(r *github.PullRequestReview) any { return r.GetSubmittedAt() }},
	{Name: "commit", Get: func(r *github.PullRequestReview) any { return map[string]string{"oid": r.GetCommitID()} }},
}

const prToReviewQuery = `query($owner:String!,$repo:String!,$number:Int!){repository(owner:$owner,name:$repo){` +
	`pullRequest(number:$number){headRefOid viewerDidAuthor}}}`

func newPRReview(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "review [<number> | <url> | <branch>]",
		Short: "Approve, request changes on, or comment on a pull request",
		Long: "Submit a review of a pull request and print the review's URL. Without an argument, review the pull request " +
			"whose head is the current branch.\n\n" +
			"Pass one of --approve, --request-changes and --comment. The last two need --body or --body-file. " +
			"At a terminal, ghm asks for what is missing; without one, it exits 2.\n\n" +
			"The review names the commit that was the pull request's head when ghm started, and ghm prints it. A push after " +
			"that is not part of the review. A push between your reading the changes and running ghm is, so compare the " +
			"commit with the one you read.\n\n" +
			"GitHub does not let authors approve or request changes on their own pull request: exit 2, kind " +
			"own_pull_request. They can use --comment. To answer a review thread, use `ghm review reply`. " +
			"Each run submits a review, even when the same one is there already.",
		Example: "  ghm pr review --approve\n" +
			"  ghm pr review 123 --approve --body \"Looks good\"\n" +
			"  ghm pr review 123 --request-changes --body-file review.md\n" +
			"  ghm pr review https://github.com/owner/repo/pull/123 --comment --body \"Reading this now\" --json url,commit\n" +
			"  ghm pr review 123 --approve --dry-run",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryRemoteWrite},
	}
	out := output.BindObject(cmd, submittedReviewFields)
	chosen := make([]bool, len(reviewKinds))
	for i, k := range reviewKinds {
		cmd.Flags().BoolVarP(&chosen[i], k.flag, k.short, false, k.usage)
	}
	cmd.MarkFlagsMutuallyExclusive("approve", "request-changes", "comment")
	flags := bindBody(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		var kind *reviewKind
		for i := range reviewKinds {
			if chosen[i] {
				kind = &reviewKinds[i]
			}
		}
		body, given, err := a.flagBody(cmd, flags)
		if err != nil {
			return err
		}
		switch {
		case kind == nil && (given || !a.io.Interactive):
			return output.UsageError("the kind of review is missing", "pass --approve, --request-changes or --comment")
		case kind == nil || !kind.needsBody:
		case given:
			if err := checkBody(body); err != nil {
				return err
			}
		case !a.io.Interactive:
			return errNoBody
		}

		ctx := cmd.Context()
		t, err := a.resolvePR(ctx, optionalArg(args))
		if err != nil {
			return err
		}
		// The head is read before anything is asked, so that a push meanwhile
		// is not part of the review.
		var data struct {
			Repository struct {
				PullRequest struct {
					HeadRefOid      string
					ViewerDidAuthor bool
				}
			}
		}
		if err := ghclient.GraphQL(ctx, t.client, prToReviewQuery, t.vars(), &data); err != nil {
			return err
		}
		pr := data.Repository.PullRequest
		a.log.Repo, a.log.Target = t.base.String(), "#"+strconv.Itoa(t.number)

		asked := kind == nil
		if asked {
			if kind, err = a.askReviewKind(); err != nil {
				return err
			}
		}
		if kind.notOwn && pr.ViewerDidAuthor {
			return &output.Error{Code: output.Usage, Kind: "own_pull_request",
				Message: fmt.Sprintf("pull request #%d is your own, and GitHub does not let you use --%s on it", t.number, kind.flag),
				Hint:    "pass --comment, or ask someone else to review it"}
		}
		if !given && (asked || kind.needsBody) {
			if kind.needsBody {
				body = a.askLine("Body: ")
				err = checkBody(body)
			} else {
				body = a.askLine("Body (optional): ")
			}
			if err != nil {
				return err
			}
		}

		review := map[string]any{"event": kind.event, "commit_id": pr.HeadRefOid}
		if body != "" {
			review["body"] = body
		}
		var posted github.PullRequestReview
		if _, err := a.send(ctx, t.client, request{Method: http.MethodPost,
			Path: fmt.Sprintf("repos/%s/pulls/%d/reviews", t.base, t.number), Body: review}, &posted); err != nil || a.dryRun {
			return err
		}
		a.log.Result.URL = posted.GetHTMLURL()
		if out.JSON() {
			return out.Print(a.io, &posted)
		}
		fmt.Fprintf(a.io.Err, "%s pull request #%d at commit %s\n", kind.done, t.number, pr.HeadRefOid)
		fmt.Fprintln(a.io.Out, posted.GetHTMLURL())
		return nil
	}
	return cmd
}

func (a *app) askReviewKind() (*reviewKind, error) {
	fmt.Fprintln(a.io.Err, "What kind of review?")
	for i, k := range reviewKinds {
		fmt.Fprintf(a.io.Err, "  %d. %s\n", i+1, k.flag)
	}
	answer := a.askLine("Number: ")
	n, err := strconv.Atoi(answer)
	if err != nil || n < 1 || n > len(reviewKinds) {
		return nil, output.UsageError(fmt.Sprintf("invalid choice %q", answer), fmt.Sprintf("enter a number from 1 to %d", len(reviewKinds)))
	}
	return &reviewKinds[n-1], nil
}
