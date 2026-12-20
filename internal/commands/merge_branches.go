package commands

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

// deletedBranch is a merged pull request's branch, and where it is deleted.
type deletedBranch struct {
	Name   string `json:"name"`
	Remote bool   `json:"remote"`
	Local  bool   `json:"local"`
	pr     mergePR
}

func (b deletedBranch) where() string {
	switch {
	case b.Remote && b.Local:
		return "on GitHub and here"
	case b.Remote:
		return "on GitHub"
	}
	return "here"
}

type deletedBranches []deletedBranch

func (l deletedBranches) String() string {
	parts := make([]string, len(l))
	for i, b := range l {
		parts[i] = fmt.Sprintf("%s (%s)", b.Name, b.where())
	}
	return strings.Join(parts, ", ")
}

// plan is a line for each branch.
func (l deletedBranches) plan() []string {
	lines := make([]string, len(l))
	for i, b := range l {
		lines[i] = fmt.Sprintf("Then delete branch %s %s.", b.Name, b.where())
	}
	return lines
}

// branchesToDelete are the branches that --delete-branch may delete once the
// pull requests are merged. It warns of those that stay.
func (p *prMerge) branchesToDelete(ctx context.Context) (deletedBranches, error) {
	if !p.flags.deleteBranch {
		return nil, nil
	}
	var branches deletedBranches
	for _, pr := range p.m.prs {
		b := deletedBranch{Name: pr.HeadRefName, pr: pr}
		keep, gone, err := p.m.remoteBranchInUse(ctx, pr)
		if err != nil {
			return nil, err
		}
		if b.Remote = keep == "" && !gone; keep != "" {
			p.warn("branch %s stays on GitHub: %s", b.Name, keep)
		}
		if p.repo == "" && localTip(ctx, b.Name) != "" {
			keep := p.m.localBranchInUse(ctx, pr)
			if b.Local = keep == ""; !b.Local {
				p.warn("your branch %s stays: %s", b.Name, keep)
			}
		}
		if b.Remote || b.Local {
			branches = append(branches, b)
		}
	}
	return branches, nil
}

const branchUseQuery = `query($owner:String!,$repo:String!,$ref:String!,$branch:String!){repository(owner:$owner,name:$repo){` +
	`ref(qualifiedName:$ref){target{oid}} ` +
	`into:pullRequests(states:OPEN,baseRefName:$branch,first:20){nodes{number}} ` +
	`from:pullRequests(states:OPEN,headRefName:$branch,first:20){nodes{number isCrossRepository}}}}`

// remoteBranchInUse says why the branch of pr has to stay on GitHub, or
// nothing when it may go. gone reports that it is not there any more.
func (m merging) remoteBranchInUse(ctx context.Context, pr mergePR) (keep string, gone bool, err error) {
	switch {
	case pr.IsCrossRepository:
		return "it is in a fork", false, nil
	case pr.HeadRefName == m.defaultBranch:
		return "it is the default branch", false, nil
	}
	var data struct {
		Repository struct {
			Ref  *struct{ Target struct{ Oid string } }
			Into connection[struct{ Number int }]
			From connection[struct {
				Number            int
				IsCrossRepository bool
			}]
		}
	}
	vars := map[string]any{"owner": m.target.base.Owner, "repo": m.target.base.Name,
		"ref": "refs/heads/" + pr.HeadRefName, "branch": pr.HeadRefName}
	if err := ghclient.GraphQL(ctx, m.target.client, branchUseQuery, vars, &data); err != nil {
		return "", false, err
	}
	r := data.Repository
	if r.Ref == nil {
		return "", true, nil
	}
	if r.Ref.Target.Oid != pr.HeadRefOid {
		return fmt.Sprintf("it has commits after %.7s, which did not merge", pr.HeadRefOid), false, nil
	}
	// Just after a merge, GitHub can still call those that merged open.
	for _, other := range r.Into.Nodes {
		if !m.has(other.Number) {
			return fmt.Sprintf("pull request #%d is based on it", other.Number), false, nil
		}
	}
	for _, other := range r.From.Nodes {
		if !m.has(other.Number) && !other.IsCrossRepository {
			return fmt.Sprintf("pull request #%d is open from it too", other.Number), false, nil
		}
	}
	return "", false, nil
}

// localBranchInUse says why the local branch named as pr's has to stay, or
// nothing when every commit of it is in pr.
func (m merging) localBranchInUse(ctx context.Context, pr mergePR) string {
	switch pr.HeadRefName {
	case m.defaultBranch:
		return "it is the default branch"
	case m.into:
		return "it is the base branch"
	}
	local := localTip(ctx, pr.HeadRefName)
	if local != pr.HeadRefOid && !repo.IsAncestor(ctx, local, pr.HeadRefOid) {
		return fmt.Sprintf("it may have commits that pull request #%d lacks", pr.Number)
	}
	return ""
}

// deleteBranches deletes branches, after it made sure again that nothing
// needs them. The merge has happened, so what fails is a warning.
func (p *prMerge) deleteBranches(ctx context.Context, branches deletedBranches) {
	for _, b := range branches {
		done := deletedBranch{Name: b.Name}
		if b.Remote {
			done.Remote = p.deleteRemoteBranch(ctx, b)
		}
		if b.Local {
			done.Local = p.deleteLocalBranch(ctx, b)
		}
		if done.Remote || done.Local {
			p.result.deleted = append(p.result.deleted, done)
		}
	}
}

func (p *prMerge) deleteRemoteBranch(ctx context.Context, b deletedBranch) bool {
	keep, gone, err := p.m.remoteBranchInUse(ctx, b.pr)
	if err == nil && keep == "" && !gone {
		ref := url.URL{Path: b.Name}
		_, err = p.send(ctx, p.m.target.client, request{Method: http.MethodDelete,
			Path: fmt.Sprintf("repos/%s/git/refs/heads/%s", p.m.target.base, ref.EscapedPath())}, nil)
		if isStatus(err, http.StatusNotFound) || isStatus(err, http.StatusUnprocessableEntity) {
			// A repository can delete the branches of merged pull requests itself.
			if _, gone, readErr := p.m.remoteBranchInUse(ctx, b.pr); readErr == nil && gone {
				err = nil
			}
		}
	}
	switch {
	case err != nil:
		p.warn("could not delete branch %s on GitHub: %s", b.Name, output.Text(err))
	case keep != "":
		p.warn("branch %s stays on GitHub: %s", b.Name, keep)
	default:
		return true
	}
	return false
}

// deleteLocalBranch deletes the local branch b. When it is the current one, it
// first moves to the base branch and brings that up to date, as gh does.
func (p *prMerge) deleteLocalBranch(ctx context.Context, b deletedBranch) bool {
	if keep := p.m.localBranchInUse(ctx, b.pr); keep != "" {
		p.warn("your branch %s stays: %s", b.Name, keep)
		return false
	}
	if current, err := repo.CurrentBranch(ctx); err == nil && current == b.Name {
		if err := p.leaveForBase(ctx); err != nil {
			p.warn("your branch %s stays, since it is checked out: %s", b.Name, output.Text(err))
			return false
		}
	}
	if _, err := p.git(ctx, "branch", "-D", "--", b.Name); err != nil {
		p.warn("your branch %s stays: %s", b.Name, output.Text(err))
		return false
	}
	return true
}

func (p *prMerge) leaveForBase(ctx context.Context) error {
	into := p.m.into
	if strings.HasPrefix(into, "-") {
		return fmt.Errorf("git cannot switch to a branch named %s", into)
	}
	remotes, err := repo.Remotes(ctx)
	if err != nil {
		return err
	}
	remote := baseRemote(remotes, p.m.target.base)
	if localTip(ctx, into) != "" {
		_, err = p.git(ctx, "checkout", "--quiet", into, "--")
	} else {
		_, err = p.git(ctx, "checkout", "--quiet", "-b", into, "--track", remote+"/"+into)
	}
	if err != nil {
		return err
	}
	p.result.switchedTo = into
	if _, err := p.git(ctx, "pull", "--quiet", "--ff-only", remote, "refs/heads/"+into); err != nil {
		p.warn("switched to %s, but could not bring it up to date: %s", into, output.Text(err))
	}
	return nil
}

// localTip is the commit of the local branch name, or "" when there is none.
func localTip(ctx context.Context, name string) string {
	sha, err := repo.Rev(ctx, "refs/heads/"+name)
	if err != nil {
		return ""
	}
	return sha
}
