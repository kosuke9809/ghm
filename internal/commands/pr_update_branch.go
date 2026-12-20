package commands

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
)

// updatablePR is a pull request as update-branch sees it.
type updatablePR struct {
	ID, URL, State, Mergeable            string
	Number                               int
	HeadRefName, HeadRefOid, BaseRefName string
	IsCrossRepository                    bool
	MaintainerCanModify                  bool
	HeadRepository                       struct{ ViewerPermission string }
	HeadRef                              struct{ Target struct{ OID string } }
	BaseRef                              struct {
		Compare struct {
			// BehindBy is nil when GitHub cannot compare the branches.
			BehindBy *int
		}
	}
}

const (
	// refs/pull/N/head is in the base repository even for a fork's branch.
	updatablePRQuery = `query($owner:String!,$repo:String!,$number:Int!,$head:String!){repository(owner:$owner,name:$repo){` +
		`pullRequest(number:$number){id url state mergeable number headRefName headRefOid baseRefName isCrossRepository ` +
		`maintainerCanModify headRepository{viewerPermission} headRef{target{oid}} baseRef{compare(headRef:$head){behindBy}}}}}`
	// GitHub's REST API can only merge.
	rebaseBranchMutation = `mutation($id:ID!,$head:GitObjectID!){updatePullRequestBranch(input:{` +
		`pullRequestId:$id,expectedHeadOid:$head,updateMethod:REBASE}){clientMutationId}}`
)

type updateStatus string

const (
	updateNotNeeded updateStatus = "up_to_date"
	updateStarted   updateStatus = "updating"
)

type branchUpdate struct {
	updatablePR
	status updateStatus
}

var branchUpdateFields = []output.Field[branchUpdate]{
	{Name: "number", Get: func(u branchUpdate) any { return u.Number }},
	{Name: "url", Get: func(u branchUpdate) any { return u.URL }},
	{Name: "status", Get: func(u branchUpdate) any { return u.status }},
	{Name: "baseRefName", Get: func(u branchUpdate) any { return u.BaseRefName }},
	{Name: "headRefName", Get: func(u branchUpdate) any { return u.HeadRefName }},
	{Name: "headRefOid", Get: func(u branchUpdate) any { return u.HeadRefOid }},
}

func newPRUpdateBranch(a *app) *cobra.Command {
	var rebase bool
	cmd := &cobra.Command{
		Use:   "update-branch [<number> | <url> | <branch>]",
		Short: "Bring a pull request's branch up to date with its base branch, on GitHub",
		Long: "Have GitHub merge the base branch into a pull request's branch, or with --rebase put the branch on top of the " +
			"base branch, and print the pull request's URL. Without an argument, use the pull request whose head is the " +
			"current branch. Nothing changes in your clone; run `git pull` there afterwards, " +
			"or `git pull --rebase` after --rebase.\n\n" +
			"GitHub does the work in the background, so the new head commit can appear a little after ghm exits. To wait " +
			"for its checks, use `ghm wait ci`. With --json, status is updating then, and headRefOid is the head before " +
			"the update.\n\n" +
			"A branch that has all of the base branch already is left as it is, and that is a success with status up_to_date. " +
			"The update covers only the head commit that ghm read: exit 9, kind head_moved, when someone pushed meanwhile.\n\n" +
			"Exits 7 when the branches conflict; 9 for a closed or merged pull request; and 4 when you may not push to " +
			"the branch, such as a fork's (kind fork_not_writable) whose author does not let maintainers edit it.",
		Example: "  ghm pr update-branch\n" +
			"  ghm pr update-branch 123 && ghm wait ci 123 --timeout 9m\n" +
			"  ghm pr update-branch 123 --rebase\n" +
			"  ghm pr update-branch https://github.com/owner/repo/pull/123 --json status\n" +
			"  ghm pr update-branch 123 --dry-run",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryRemoteWrite},
	}
	out := output.BindObject(cmd, branchUpdateFields)
	cmd.Flags().BoolVar(&rebase, "rebase", false, "Rebase the branch onto the base branch instead of merging")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		t, err := a.resolvePR(ctx, optionalArg(args))
		if err != nil {
			return err
		}
		pr, err := t.updatablePR(ctx)
		if err != nil {
			return err
		}
		u := branchUpdate{pr, updateStarted}
		if behind := u.BaseRef.Compare.BehindBy; u.State == "OPEN" && behind != nil && *behind == 0 {
			u.status = updateNotNeeded
		} else {
			if err := u.blocker(); err != nil {
				return err
			}
			a.log.Repo, a.log.Target, a.log.Result.URL = t.base.String(), "#"+strconv.Itoa(u.Number), u.URL
			err := a.updateBranch(ctx, t, pr, rebase)
			if err != nil && strings.Contains(err.Error(), "no new commits on the base branch") {
				u.status = updateNotNeeded
			} else if err != nil {
				return u.refusal(err)
			}
		}
		if a.dryRun {
			return nil
		}
		if u.status == updateNotNeeded {
			fmt.Fprintf(a.io.Err, "the branch is already up to date with %s\n", u.BaseRefName)
		} else {
			doing := fmt.Sprintf("merging %s into the branch", u.BaseRefName)
			if rebase {
				doing = "rebasing the branch onto " + u.BaseRefName
			}
			fmt.Fprintf(a.io.Err, "GitHub is %s in the background; to wait for its checks, run `ghm wait ci %s --timeout 9m`\n", doing, u.URL)
		}
		if out.JSON() {
			return out.Print(a.io, u)
		}
		fmt.Fprintln(a.io.Out, u.URL)
		return nil
	}
	return cmd
}

// updatablePR reads t. For about a second after a push or an update, GitHub
// shows the pull request with the commit before it, though the branch has the
// new one already. What it says of conflicts and of the base branch is about
// the old commit then, so it is left out.
func (t prTarget) updatablePR(ctx context.Context) (updatablePR, error) {
	vars := t.vars()
	vars["head"] = fmt.Sprintf("refs/pull/%d/head", t.number)
	var data struct {
		Repository struct{ PullRequest updatablePR }
	}
	err := ghclient.GraphQL(ctx, t.client, updatablePRQuery, vars, &data)
	pr := data.Repository.PullRequest
	if head := pr.HeadRef.Target.OID; head != "" && head != pr.HeadRefOid {
		pr.HeadRefOid, pr.Mergeable, pr.BaseRef.Compare.BehindBy = head, "", nil
	}
	return pr, err
}

func (a *app) updateBranch(ctx context.Context, t prTarget, pr updatablePR, rebase bool) error {
	if rebase {
		return a.mutate(ctx, t.client, rebaseBranchMutation, map[string]any{"id": pr.ID, "head": pr.HeadRefOid}, &struct{}{})
	}
	_, err := a.send(ctx, t.client, request{Method: http.MethodPut,
		Path: fmt.Sprintf("repos/%s/pulls/%d/update-branch", t.base, pr.Number),
		Body: map[string]any{"expected_head_sha": pr.HeadRefOid}}, nil)
	if _, accepted := errors.AsType[*github.AcceptedError](err); accepted {
		return nil
	}
	return err
}

// blocker is why p's branch cannot be updated, as far as that is known
// beforehand. GitHub does not rebase a branch whose merge conflicts either.
func (p updatablePR) blocker() error {
	switch {
	case p.State != "OPEN":
		state := strings.ToLower(p.State)
		return &output.Error{Code: output.Unmet, Kind: state, Message: fmt.Sprintf("pull request #%d is %s, so its branch is not updated", p.Number, state)}
	case p.Mergeable == "CONFLICTING":
		return p.conflict()
	case p.IsCrossRepository && !p.MaintainerCanModify && !slices.Contains([]string{"ADMIN", "MAINTAIN", "WRITE"}, p.HeadRepository.ViewerPermission):
		return &output.Error{Code: output.Forbidden, Kind: "fork_not_writable",
			Message: fmt.Sprintf("the branch of pull request #%d is in a fork that you cannot push to", p.Number),
			Hint:    "ask its author to update the branch, or to allow edits from maintainers"}
	}
	return nil
}

func (p updatablePR) conflict() *output.Error {
	return &output.Error{Code: output.Conflict, Kind: "conflict",
		Message: fmt.Sprintf("the branch of pull request #%d conflicts with %s, so GitHub cannot update it", p.Number, p.BaseRefName),
		Hint:    fmt.Sprintf("merge or rebase onto %s in your clone, resolve the conflicts and push", p.BaseRefName)}
}

// refusal is what err, from updating p's branch, means. GitHub tells its
// refusals apart only by their text, which differs between REST and GraphQL.
func (p updatablePR) refusal(err error) error {
	text := err.Error()
	switch {
	case strings.Contains(text, "merge conflict"):
		return p.conflict()
	case strings.Contains(text, "RebaseConflictError"):
		conflict := p.conflict()
		if p.Mergeable == "MERGEABLE" {
			conflict.Hint = "a merge has no conflicts: run the same command without --rebase"
		}
		return conflict
	case strings.Contains(text, "head sha"):
		return &output.Error{Code: output.Unmet, Kind: "head_moved",
			Message: fmt.Sprintf("someone pushed to the branch of pull request #%d meanwhile, which was at %.7s", p.Number, p.HeadRefOid),
			Hint:    "look at the new commits, then run the same command again"}
	case strings.Contains(text, "base changed"):
		return &output.Error{Code: output.Unmet, Kind: "base_moved",
			Message: fmt.Sprintf("GitHub did not rebase pull request #%d, because %s changed", p.Number, p.BaseRefName),
			Hint:    "run the same command again"}
	}
	return err
}
