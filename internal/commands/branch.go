package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

func newBranch(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "branch",
		Short:   "Work with local branches",
		Example: "  ghm branch clean --dry-run\n  ghm branch clean --yes",
	}
	cmd.AddCommand(newBranchClean(a))
	return cmd
}

func newBranchClean(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "clean",
		Short: "Delete the local branches that are merged",
		Long: "Delete the local branches that are merged, and say how to get each one back. Nothing changes on GitHub.\n\n" +
			"A branch is merged when every commit of it is in a merged pull request from a branch of its name, which also " +
			"finds squash and rebase merges, or in the default branch as your last git fetch left it. A new branch that has " +
			"no commit of its own yet is in the default branch too. ghm does not fetch.\n\n" +
			"A branch with a commit that is in neither is never deleted, nor is the default branch, the current branch, or " +
			"one that another worktree is on or is rebasing. Those that are merged are listed as kept, with the reason.\n\n" +
			"The deleted branches and their commits go to the local log too. git drops a commit that no branch has " +
			"after some weeks.",
		Example: "  ghm branch clean --dry-run\n" +
			"  ghm branch clean --yes\n" +
			"  ghm branch clean --yes --json branch,action,reason,restore",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{categoryKey: categoryIrreversible, asksLaterKey: ""},
	}
	out := output.BindList(cmd, cleanedFields)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		branches, err := a.cleanBranches(cmd.Context())
		switch {
		case err != nil:
			return err
		case a.dryRun:
			for _, b := range branches {
				if b.action == kept {
					fmt.Fprintln(a.io.Err, b)
				}
			}
			return nil
		case out.JSON():
			return out.Print(a.io, branches)
		}
		for _, b := range branches {
			fmt.Fprintln(a.io.Out, b)
		}
		if !slices.ContainsFunc(branches, func(b cleanedBranch) bool { return b.action == deleted }) {
			fmt.Fprintln(a.io.Err, a.idle)
		}
		return nil
	}
	return cmd
}

const (
	deleted action = "deleted"
	kept    action = "kept"
)

// keepReason is why a merged branch is kept.
type keepReason string

const (
	onCurrent  keepReason = "current_branch"
	inWorktree keepReason = "in_worktree"
	newCommits keepReason = "new_commits"
	gitRefused keepReason = "git_refused"
)

// cleanedBranch is a merged branch and what branch clean did with it.
type cleanedBranch struct {
	name, oid string
	// number is the merged pull request, or nil when only the default branch
	// into has the branch.
	number *int
	into   string
	action action
	reason keepReason
	// worktree is the directory of the worktree that needs the branch.
	worktree string
}

var cleanedFields = []output.Field[cleanedBranch]{
	{Name: "branch", Get: func(b cleanedBranch) any { return b.name }},
	{Name: "oid", Get: func(b cleanedBranch) any { return b.oid }},
	{Name: "pullRequest", Get: func(b cleanedBranch) any { return b.number }},
	{Name: "action", Get: func(b cleanedBranch) any { return b.action }},
	{Name: "reason", Get: func(b cleanedBranch) any { return b.reason }},
	{Name: "worktree", Get: func(b cleanedBranch) any { return b.worktree }},
	{Name: "restore", Get: func(b cleanedBranch) any { return b.restore() }},
}

// restore is the command that brings a deleted branch back.
func (b cleanedBranch) restore() string {
	if b.action != deleted {
		return ""
	}
	return shellLine("git", "branch", b.name, b.oid)
}

func (b cleanedBranch) merged() string {
	if b.number == nil {
		return "in " + b.into
	}
	return fmt.Sprintf("pull request #%d is merged", *b.number)
}

func (b cleanedBranch) String() string {
	s := fmt.Sprintf("%s %s (%s)", b.action, b.name, b.merged())
	switch b.reason {
	case onCurrent:
		return s + ": it is the current branch"
	case inWorktree:
		return s + ": the worktree " + b.worktree + " is using it"
	case newCommits:
		return s + ": it has commits that the pull request lacks"
	case gitRefused:
		return s + ": git did not delete it"
	}
	return s + "; to get it back: " + b.restore()
}

func (a *app) cleanBranches(ctx context.Context) ([]cleanedBranch, error) {
	a.idle = "no merged branches to delete"
	branches, err := a.mergedBranches(ctx)
	if err != nil {
		return nil, err
	}
	if err := a.consentToDelete(branches); err != nil {
		return nil, err
	}
	for i := range branches {
		if b := &branches[i]; b.action == deleted {
			if err := a.deleteBranch(ctx, *b); err != nil {
				fmt.Fprintf(a.io.Err, "warning: could not delete %s: %v\n", b.name, err)
				b.action, b.reason = kept, gitRefused
			}
		}
	}
	return branches, nil
}

// consentToDelete names the branches that would go, and asks nothing when none
// would.
func (a *app) consentToDelete(branches []cleanedBranch) error {
	lines := []string{"Delete from this repository:"}
	for _, b := range branches {
		if b.action == deleted {
			lines = append(lines, fmt.Sprintf("  %s (%s)", b.name, b.merged()))
		}
	}
	if len(lines) == 1 {
		return nil
	}
	return a.consent(plainLines(lines) + "\nThis prints how to get each one back.")
}

// deleteBranch deletes b unless it moved since ghm looked at it.
func (a *app) deleteBranch(ctx context.Context, b cleanedBranch) error {
	if a.dryRun {
		a.plan = append(a.plan, gitCommand{Command: []string{"git", "branch", "-D", "--", b.name}, Note: b.merged() + ", at " + b.oid})
		return nil
	}
	if oid, err := repo.Rev(ctx, "refs/heads/"+b.name); err != nil || oid != b.oid {
		return errors.Join(errors.New("it changed meanwhile"), err)
	}
	if _, err := repo.Run(ctx, "branch", "-D", "--", b.name); err != nil {
		return err
	}
	a.wrote = true
	a.log.Target = strings.TrimSpace(a.log.Target + " " + b.name + "@" + b.oid)
	return nil
}

// mergedBranches lists the merged branches with what to do with each. Only
// --dry-run stops before doing it.
func (a *app) mergedBranches(ctx context.Context) ([]cleanedBranch, error) {
	locals, err := repo.LocalBranches(ctx)
	if err != nil {
		return nil, err
	}
	current, err := repo.CurrentBranch(ctx)
	if err != nil && !errors.Is(err, repo.ErrDetachedHead) {
		return nil, err
	}
	inUse, err := repo.BranchesInUse(ctx)
	if err != nil {
		return nil, err
	}
	base, client, err := a.baseClient(ctx, repo.Repo{})
	if err != nil {
		return nil, err
	}
	a.log.Repo = base.String()
	found, err := findMergedPRs(ctx, client, base, locals)
	if err != nil {
		return nil, err
	}
	inDefault, err := a.inDefaultBranch(ctx, base, found.defaultBranch)
	if err != nil {
		return nil, err
	}
	var all []cleanedBranch
	for _, local := range locals {
		if local.Name == found.defaultBranch {
			continue
		}
		b := cleanedBranch{name: local.Name, oid: local.OID, into: found.defaultBranch, action: deleted}
		pr, state := found.pullRequest(ctx, local)
		switch {
		case state == prHasAll:
			b.number = &pr.Number
		case inDefault[local.Name]:
		case state == prLacksSome:
			b.number, b.reason = &pr.Number, newCommits
		default:
			continue
		}
		switch dir, used := inUse[local.Name]; {
		case b.reason != "":
		case local.Name == current:
			b.reason = onCurrent
		case used:
			b.reason, b.worktree = inWorktree, dir
		}
		if b.reason != "" {
			b.action = kept
		}
		all = append(all, b)
	}
	return all, nil
}

// inDefaultBranch is the set of local branches that the default branch of base
// has, as git last fetched it. The local default branch can have merges that
// are not pushed.
func (a *app) inDefaultBranch(ctx context.Context, base repo.Repo, defaultBranch string) (map[string]bool, error) {
	remotes, err := repo.Remotes(ctx)
	if err != nil {
		return nil, err
	}
	ref := "refs/remotes/" + remoteFor(remotes, base) + "/" + defaultBranch
	if _, err := repo.Rev(ctx, ref); err != nil {
		fmt.Fprintf(a.io.Err, "note: git has not fetched the default branch of %s from a remote here, so only merged pull requests count\n", base)
		return nil, nil
	}
	return repo.MergedBranches(ctx, ref)
}

type mergedPR struct {
	Number            int
	HeadRefOid        string
	IsCrossRepository bool
}

// mergedPRs is what GitHub knows of the local branches. byHead has the merged
// pull requests from a branch name, newest first, and commits the commits of
// those whose head git does not have.
type mergedPRs struct {
	defaultBranch string
	byHead        map[string][]mergedPR
	commits       map[int][]string
}

// Each aliased field of a query is one branch or pull request.
const (
	headsPerQuery   = 50
	commitsPerQuery = 20
)

func findMergedPRs(ctx context.Context, c *github.Client, base repo.Repo, locals []repo.LocalBranch) (mergedPRs, error) {
	found := mergedPRs{byHead: map[string][]mergedPR{}, commits: map[int][]string{}}
	var heads []string
	for _, b := range locals {
		heads = append(heads, headNames(b)...)
	}
	slices.Sort(heads)
	for chunk := range slices.Chunk(slices.Compact(heads), headsPerQuery) {
		vars := map[string]any{"owner": base.Owner, "repo": base.Name}
		params, fields := "", "defaultBranchRef{name}"
		for i, head := range chunk {
			alias := fmt.Sprintf("h%d", i)
			vars[alias] = head
			params += ",$" + alias + ":String!"
			fields += " " + alias + ":pullRequests(headRefName:$" + alias + ",states:MERGED,first:10," +
				"orderBy:{field:CREATED_AT,direction:DESC}){nodes{number headRefOid isCrossRepository}}"
		}
		data, err := aliased(ctx, c, params, fields, vars)
		if err != nil {
			return found, err
		}
		var ref struct{ Name string }
		if err := json.Unmarshal(data["defaultBranchRef"], &ref); err != nil {
			return found, err
		}
		found.defaultBranch = ref.Name
		for i, head := range chunk {
			var prs connection[mergedPR]
			if err := json.Unmarshal(data[fmt.Sprintf("h%d", i)], &prs); err != nil {
				return found, err
			}
			found.byHead[head] = prs.Nodes
		}
	}
	return found, found.fetchCommits(ctx, c, base, locals)
}

// fetchCommits fills commits. A pull request has commits that git lacks when
// someone else, or GitHub's own "Update branch", pushed to it.
func (m mergedPRs) fetchCommits(ctx context.Context, c *github.Client, base repo.Repo, locals []repo.LocalBranch) error {
	var unknown []int
	for _, b := range locals {
		for _, pr := range m.candidates(b) {
			if pr.HeadRefOid == b.OID {
				break
			}
			if _, err := repo.Rev(ctx, pr.HeadRefOid); err != nil {
				unknown = append(unknown, pr.Number)
			}
		}
	}
	slices.Sort(unknown)
	for chunk := range slices.Chunk(slices.Compact(unknown), commitsPerQuery) {
		fields := ""
		for _, number := range chunk {
			fields += fmt.Sprintf(" p%d:pullRequest(number:%[1]d){commits(last:100){nodes{commit{oid}}}}", number)
		}
		data, err := aliased(ctx, c, "", fields, map[string]any{"owner": base.Owner, "repo": base.Name})
		if err != nil {
			return err
		}
		for _, number := range chunk {
			var pr struct {
				Commits connection[struct{ Commit struct{ Oid string } }]
			}
			if err := json.Unmarshal(data[fmt.Sprintf("p%d", number)], &pr); err != nil {
				return err
			}
			for _, n := range pr.Commits.Nodes {
				m.commits[number] = append(m.commits[number], n.Commit.Oid)
			}
		}
	}
	return nil
}

// aliased queries fields of the repository and returns each by its alias.
func aliased(ctx context.Context, c *github.Client, params, fields string, vars map[string]any) (map[string]json.RawMessage, error) {
	var data struct{ Repository map[string]json.RawMessage }
	query := "query($owner:String!,$repo:String!" + params + "){repository(owner:$owner,name:$repo){" + fields + "}}"
	err := ghclient.GraphQL(ctx, c, query, vars, &data)
	return data.Repository, err
}

// headNames are the names that b can have on GitHub: its own, and that of the
// branch it follows.
func headNames(b repo.LocalBranch) []string {
	if name, ok := strings.CutPrefix(b.Merge, "refs/heads/"); ok && name != b.Name {
		return []string{b.Name, name}
	}
	return []string{b.Name}
}

// candidates are the merged pull requests that can be b's. A branch that
// follows the default branch was only started from it.
func (m mergedPRs) candidates(b repo.LocalBranch) []mergedPR {
	var prs []mergedPR
	for _, name := range headNames(b) {
		if name != m.defaultBranch {
			prs = append(prs, m.byHead[name]...)
		}
	}
	return prs
}

// prState is how a branch stands to its merged pull request.
type prState int

const (
	noPR prState = iota
	// prHasAll means that the pull request has every commit of the branch, so
	// GitHub keeps them too, even once the branch there is deleted.
	prHasAll
	prLacksSome
)

func (m mergedPRs) pullRequest(ctx context.Context, b repo.LocalBranch) (mergedPR, prState) {
	prs := m.candidates(b)
	for _, pr := range prs {
		if pr.HeadRefOid == b.OID || slices.Contains(m.commits[pr.Number], b.OID) || repo.IsAncestor(ctx, b.OID, pr.HeadRefOid) {
			return pr, prHasAll
		}
	}
	for _, pr := range prs {
		// Another fork's branch can have the same name by chance.
		if !pr.IsCrossRepository || repo.IsAncestor(ctx, pr.HeadRefOid, b.OID) {
			return pr, prLacksSome
		}
	}
	return mergedPR{}, noPR
}
