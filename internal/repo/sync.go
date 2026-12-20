package repo

import (
	"context"
	"os"
	"slices"
	"strings"
)

// Operation is what git is in the middle of in the current worktree.
type Operation struct {
	// Name is the git command, such as merge or rebase, or "" for none.
	Name string
	// Merging is the commit that a merge takes in.
	Merging string
	// Branch is the branch that a rebase goes back to.
	Branch string
	// Ours reports whether MarkRebase marked the rebase.
	Ours bool
}

// rebaseMark is in git's directory for the rebase, so it goes when the rebase
// ends, however it ends.
const rebaseMark = "rebase-merge/ghm-pr-sync"

// Undo is the git command that gives up on o.
func (o Operation) Undo() string {
	if o.Name == "bisect" {
		return "git bisect reset"
	}
	return "git " + o.Name + " --abort"
}

// operationFiles are the files that git keeps while an operation is in
// progress. git am has rebase-apply too, so it goes before rebase.
var operationFiles = []struct{ file, name string }{
	{"rebase-merge", "rebase"},
	{"rebase-apply/applying", "am"},
	{"rebase-apply", "rebase"},
	{"MERGE_HEAD", "merge"},
	{"CHERRY_PICK_HEAD", "cherry-pick"},
	{"REVERT_HEAD", "revert"},
	{"sequencer/todo", "cherry-pick"},
	{"BISECT_LOG", "bisect"},
}

func InProgress(ctx context.Context) (Operation, error) {
	files := []string{"rebase-merge/head-name", rebaseMark}
	for _, f := range operationFiles {
		files = append(files, f.file)
	}
	paths, err := gitPaths(ctx, files...)
	if err != nil {
		return Operation{}, err
	}
	i := slices.IndexFunc(paths[2:], func(path string) bool { _, err := os.Stat(path); return err == nil })
	if i < 0 {
		return Operation{}, nil
	}
	op := Operation{Name: operationFiles[i].name}
	if op.Name == "merge" {
		commit, err := os.ReadFile(paths[2+i])
		op.Merging = strings.TrimSpace(string(commit))
		return op, err
	}
	head, _ := os.ReadFile(paths[0])
	op.Branch = strings.TrimPrefix(strings.TrimSpace(string(head)), "refs/heads/")
	_, err = os.Stat(paths[1])
	op.Ours = err == nil
	return op, nil
}

// MarkRebase marks the rebase in progress, if there is one, as started by ghm.
func MarkRebase(ctx context.Context) error {
	paths, err := gitPaths(ctx, rebaseMark)
	if err != nil {
		return err
	}
	if err := os.WriteFile(paths[0], nil, 0o644); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// gitPaths are the absolute paths of files in the current worktree's git
// directory.
func gitPaths(ctx context.Context, files ...string) ([]string, error) {
	args := []string{"rev-parse", "--path-format=absolute"}
	for _, f := range files {
		args = append(args, "--git-path", f)
	}
	out, err := git(ctx, args...)
	return strings.Split(strings.TrimSuffix(out, "\n"), "\n"), err
}

// ConflictedFiles lists the files that the operation in progress left for
// someone to resolve: those that git still has as unmerged, and those added to
// the index with the conflict markers in them.
func ConflictedFiles(ctx context.Context, root string) (unmerged, marked []string, err error) {
	if unmerged, err = stagedPaths(ctx, root, "--unmerged"); err != nil {
		return nil, nil, err
	}
	resolved, err := stagedPaths(ctx, root, "--resolve-undo")
	if err != nil || len(resolved) == 0 {
		return unmerged, nil, err
	}
	out, err := git(ctx, append([]string{"-C", root, "--literal-pathspecs", "grep", "--cached", "--basic-regexp", "-l", "-z",
		"-e", "^<<<<<<< ", "-e", "^>>>>>>> ", "--"}, resolved...)...)
	if err != nil && exitCode(err) != 1 {
		return nil, nil, err
	}
	return unmerged, splitNUL(out), nil
}

func stagedPaths(ctx context.Context, root, which string) ([]string, error) {
	out, err := git(ctx, "-C", root, "ls-files", which, "-z")
	var paths []string
	for _, entry := range splitNUL(out) {
		_, path, _ := strings.Cut(entry, "\t")
		paths = append(paths, path)
	}
	return slices.Compact(paths), err
}

// Overwritten lists the files in the worktree that git does not track and that
// taking in base would replace. git itself replaces an ignored file without a
// word. A rebase also writes the files of each commit it moves.
func Overwritten(ctx context.Context, root, base string, rebase bool) ([]string, error) {
	// A merge writes what changed in base since the branch started. A rebase
	// starts from base as it is.
	changes := "HEAD..." + base
	if rebase {
		changes = "HEAD.." + base
	}
	out, err := git(ctx, "-C", root, "diff", "--no-relative", "--no-renames", "--name-only", "--diff-filter=d", "-z", changes)
	if err != nil {
		return nil, err
	}
	written := splitNUL(out)
	if rebase {
		out, err := git(ctx, "-C", root, "log", "--no-show-signature", "--no-relative", "--no-renames", "--name-only", "--diff-filter=d", "--format=", "-z", base+"..HEAD")
		if err != nil {
			return nil, err
		}
		written = append(written, splitNUL(out)...)
	}
	if len(written) == 0 {
		return nil, nil
	}
	if out, err = git(ctx, "-C", root, "ls-files", "--others", "-z"); err != nil {
		return nil, err
	}
	// An untracked file is in the way of a file of its name, of one in a
	// directory of its name, and of one named like a directory it is in.
	writes := map[string]bool{}
	for _, path := range written {
		for dir := path; dir != ""; dir = parent(dir) {
			writes[dir] = writes[dir] || dir == path
		}
	}
	var lost []string
	for _, file := range splitNUL(out) {
		file = strings.TrimSuffix(file, "/")
		_, inTheWay := writes[file]
		for dir := parent(file); dir != "" && !inTheWay; dir = parent(dir) {
			inTheWay = writes[dir]
		}
		if inTheWay {
			lost = append(lost, file)
		}
	}
	return lost, nil
}

// parent is the directory of a slash-separated path, or "" at the top.
func parent(path string) string {
	return path[:max(strings.LastIndex(path, "/"), 0)]
}

func splitNUL(out string) []string {
	return strings.FieldsFunc(out, func(r rune) bool { return r == 0 })
}

// BranchHad reports whether commit is in the history of tip, or of another
// commit that the reflog says branch was at. It tells commits that branch
// rewrote from those that it never had, as git push --force-if-includes does.
func BranchHad(ctx context.Context, branch, tip, commit string) bool {
	if _, err := Rev(ctx, commit); err != nil {
		return false
	}
	entries, _ := git(ctx, "rev-list", "--walk-reflogs", "--max-count=1000", "refs/heads/"+branch, "--")
	args := []string{"rev-list", "--ignore-missing", "--max-count=1", commit, "--not", tip}
	missing, err := git(ctx, append(args, strings.Fields(entries)...)...)
	return err == nil && missing == ""
}
