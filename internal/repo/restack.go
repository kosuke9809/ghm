package repo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
)

// ForkPoint is the commit that commit forked from ref at, by ref's reflog, or
// "" when git cannot tell.
func ForkPoint(ctx context.Context, ref, commit string) string {
	out, err := git(ctx, "merge-base", "--fork-point", ref, commit)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// OwnCommits lists, oldest first, the commits of head after from, as git
// rebase picks them for a rebase onto onto: no merges, and none whose change
// onto has already. Each is its hash and subject, as a todo list names it.
func OwnCommits(ctx context.Context, onto, from, head string) ([]string, error) {
	out, err := git(ctx, "log", "--no-show-signature", "--no-color", "--format=%H %s", "--reverse", "--no-merges", "--right-only", "--cherry-pick",
		onto+"..."+head, "^"+from, "--")
	return strings.FieldsFunc(out, func(r rune) bool { return r == '\n' }), err
}

// HasOwnWork reports whether head has a commit after limit whose change
// upstream has neither as that commit nor as another.
func HasOwnWork(ctx context.Context, upstream, head, limit string) (bool, error) {
	out, err := git(ctx, "cherry", upstream, head, limit)
	return strings.HasPrefix(out, "+") || strings.Contains(out, "\n+"), err
}

// Clean reports whether the worktree has no changes to tracked files, staged
// or not.
func Clean(ctx context.Context) (bool, error) {
	out, err := git(ctx, "status", "--porcelain", "--untracked-files=no")
	return strings.TrimSpace(out) == "", err
}

// RemoteHeads asks remote which of branches it has, and returns their
// commits by name.
func RemoteHeads(ctx context.Context, remote string, branches []string) (map[string]string, error) {
	args := []string{"ls-remote", "--heads", "--", remote}
	for _, b := range branches {
		args = append(args, branchRefs+b)
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = append(os.Environ(), "GCM_INTERACTIVE=never", "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=")
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git ls-remote %s: %w: %s", remote, err, strings.TrimSpace(stderr.String()))
	}
	heads := map[string]string{}
	for line := range strings.Lines(stdout.String()) {
		oid, ref, _ := strings.Cut(strings.TrimSpace(line), "\t")
		// A pattern matches the end of a ref, so it can match other refs too.
		if name, ok := strings.CutPrefix(ref, branchRefs); ok && slices.Contains(branches, name) {
			heads[name] = oid
		}
	}
	return heads, nil
}

// stackMark is in git's directory for the rebase, so it goes when the rebase
// ends, however it ends.
const stackMark = "rebase-merge/ghm-stack-rebase"

// MarkStackRebase marks the rebase in progress as one of a stack, with note
// for the command that finishes it.
func MarkStackRebase(ctx context.Context, note []byte) error {
	paths, err := gitPaths(ctx, stackMark)
	if err != nil {
		return err
	}
	return os.WriteFile(paths[0], note, 0o644)
}

// StackRebase returns the note of the stack rebase in progress, or nil when
// none is.
func StackRebase(ctx context.Context) ([]byte, error) {
	paths, err := gitPaths(ctx, stackMark)
	if err != nil {
		return nil, err
	}
	note, err := os.ReadFile(paths[0])
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return note, err
}

// RebaseBuilding is the branch that the rebase in progress is building when
// it stopped: the next one that its todo list updates, or else the branch that
// it rebases.
func RebaseBuilding(ctx context.Context) (string, error) {
	paths, err := gitPaths(ctx, "rebase-merge/git-rebase-todo", "rebase-merge/head-name")
	if err != nil {
		return "", err
	}
	todo, _ := os.ReadFile(paths[0])
	for line := range strings.Lines(string(todo)) {
		if ref, ok := strings.CutPrefix(strings.TrimSpace(line), "update-ref "+branchRefs); ok {
			return ref, nil
		}
	}
	head, err := os.ReadFile(paths[1])
	return strings.TrimPrefix(strings.TrimSpace(string(head)), branchRefs), err
}
