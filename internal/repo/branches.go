package repo

import (
	"context"
	"os"
	"strings"
)

// LocalBranch is a branch of the repository. Merge is the full name of the ref
// it follows on its remote, or "".
type LocalBranch struct{ Name, OID, Merge string }

const branchRefs = "refs/heads/"

// LocalBranches lists the branches by name, without those that are only
// another name for a ref.
func LocalBranches(ctx context.Context) ([]LocalBranch, error) {
	if err := requireRepository(ctx); err != nil {
		return nil, err
	}
	config, err := git(ctx, "config", "-z", "--get-regexp", `^branch\..*\.merge$`)
	if err != nil && exitCode(err) != 1 {
		return nil, err
	}
	merges := map[string]string{}
	for entry := range strings.SplitSeq(config, "\x00") {
		key, merge, _ := strings.Cut(entry, "\n")
		merges[strings.TrimSuffix(strings.TrimPrefix(key, "branch."), ".merge")] = merge
	}
	out, err := git(ctx, "for-each-ref", "--format=%(refname) %(objectname) %(symref)", branchRefs)
	if err != nil {
		return nil, err
	}
	var branches []LocalBranch
	for line := range strings.Lines(out) {
		if fields := strings.Fields(line); len(fields) == 2 {
			name := strings.TrimPrefix(fields[0], branchRefs)
			branches = append(branches, LocalBranch{name, fields[1], merges[name]})
		}
	}
	return branches, nil
}

// MergedBranches is the set of local branches whose every commit ref has.
func MergedBranches(ctx context.Context, ref string) (map[string]bool, error) {
	out, err := git(ctx, "for-each-ref", "--format=%(refname)", "--merged="+ref, branchRefs)
	if err != nil {
		return nil, err
	}
	merged := map[string]bool{}
	for name := range strings.FieldsSeq(out) {
		merged[strings.TrimPrefix(name, branchRefs)] = true
	}
	return merged, nil
}

// BranchesInUse maps each branch that a worktree needs to that worktree's
// directory. It is on the branch, or a rebase or bisect in progress there goes
// back to it or moves it at the end.
func BranchesInUse(ctx context.Context) (map[string]string, error) {
	all, err := Worktrees(ctx)
	if err != nil {
		return nil, err
	}
	used := map[string]string{}
	for _, w := range all {
		if w.Branch != "" {
			used[w.Branch] = w.Dir
		}
		// It fails for a worktree whose directory is gone, which has nothing in progress.
		paths, _ := git(ctx, "-C", w.Dir, "rev-parse", "--path-format=absolute", "--git-path", "rebase-merge/head-name",
			"--git-path", "rebase-apply/head-name", "--git-path", "rebase-merge/update-refs", "--git-path", "BISECT_START")
		for path := range strings.Lines(paths) {
			path = strings.TrimSuffix(path, "\n")
			content, _ := os.ReadFile(path)
			for line := range strings.Lines(string(content)) {
				line = strings.TrimSuffix(line, "\n")
				name, isRef := strings.CutPrefix(line, branchRefs)
				if isRef || strings.HasSuffix(path, "BISECT_START") {
					used[name] = w.Dir
				}
			}
		}
	}
	return used, nil
}
