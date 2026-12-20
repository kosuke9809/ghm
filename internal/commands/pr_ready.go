package commands

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
)

const (
	prDraftQuery = `query($owner:String!,$repo:String!,$number:Int!){repository(owner:$owner,name:$repo){` +
		`planFeatures{draftPullRequests} pullRequest(number:$number){` + prSelection + `}}}`
	// GitHub's REST API cannot change the draft state.
	readyMutation = `mutation($id:ID!){changed:markPullRequestReadyForReview(input:{pullRequestId:$id}){pullRequest{` + prSelection + `}}}`
	draftMutation = `mutation($id:ID!){changed:convertPullRequestToDraft(input:{pullRequestId:$id}){pullRequest{` + prSelection + `}}}`
)

func newPRReady(a *app) *cobra.Command {
	var undo bool
	cmd := &cobra.Command{
		Use:   "ready [<number> | <url> | <branch>]",
		Short: "Mark a draft pull request as ready for review",
		Long: "Mark a draft pull request as ready for review, or with --undo turn it back into a draft, and print its URL. " +
			"Without an argument, use the pull request whose head is the current branch.\n\n" +
			"A pull request that is in the wanted state already is left as it is, and that is a success. " +
			"A closed or merged one exits 9. So does --undo in a repository whose GitHub plan has no drafts " +
			"(kind drafts_unavailable).\n\n" +
			"--json prints the pull request with the fields of `ghm pr list`.",
		Example: "  ghm pr ready\n" +
			"  ghm pr ready 123 --json number,isDraft\n" +
			"  ghm pr ready https://github.com/owner/repo/pull/123\n" +
			"  ghm pr ready 123 --undo\n" +
			"  ghm pr ready 123 --dry-run",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryRemoteWrite},
	}
	out := output.BindObject(cmd, prFields)
	cmd.Flags().BoolVar(&undo, "undo", false, "Convert the pull request to a draft")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		t, err := a.resolvePR(ctx, optionalArg(args))
		if err != nil {
			return err
		}
		var found struct {
			Repository struct {
				PlanFeatures struct{ DraftPullRequests bool }
				PullRequest  pullRequest
			}
		}
		if err := ghclient.GraphQL(ctx, t.client, prDraftQuery, t.vars(), &found); err != nil {
			return err
		}
		pr := found.Repository.PullRequest
		if pr.State != "OPEN" {
			state := strings.ToLower(pr.State)
			return &output.Error{Code: output.Unmet, Kind: state,
				Message: fmt.Sprintf("pull request #%d is %s, so its draft state cannot change", pr.Number, state)}
		}
		mutation, state := readyMutation, "ready for review"
		if undo {
			mutation, state = draftMutation, "a draft"
		}
		switch {
		case pr.IsDraft == undo:
			fmt.Fprintf(a.io.Err, "pull request #%d is already %s\n", pr.Number, state)
		case undo && !found.Repository.PlanFeatures.DraftPullRequests:
			return &output.Error{Code: output.Unmet, Kind: "drafts_unavailable",
				Message: fmt.Sprintf("the GitHub plan of %s has no draft pull requests", t.base)}
		default:
			a.log.Repo, a.log.Target, a.log.Result.URL = t.base.String(), "#"+strconv.Itoa(pr.Number), pr.URL
			var data struct {
				Changed struct{ PullRequest *pullRequest }
			}
			if err := a.mutate(ctx, t.client, mutation, map[string]any{"id": pr.ID}, &data); err != nil {
				return err
			}
			// GitHub answers null, without an error, when someone else made the
			// same change in between.
			pr.IsDraft = undo
			if changed := data.Changed.PullRequest; changed != nil {
				pr = *changed
			}
		}
		if a.dryRun {
			return nil
		}
		if out.JSON() {
			return out.Print(a.io, pr)
		}
		fmt.Fprintln(a.io.Out, pr.URL)
		return nil
	}
	return cmd
}
