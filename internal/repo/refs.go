package repo

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// CommonDir returns the absolute path of the git directory that all worktrees
// of the repository share.
func CommonDir(ctx context.Context) (string, error) {
	if err := requireRepository(ctx); err != nil {
		return "", err
	}
	out, err := git(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
	return strings.TrimSpace(out), err
}

// RemoteHead returns the branch that remote's HEAD names, as the last fetch
// saw it, or "" when git does not know it.
func RemoteHead(ctx context.Context, remote string) string {
	out, err := git(ctx, "symbolic-ref", "--quiet", "refs/remotes/"+remote+"/HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(out), "refs/remotes/"+remote+"/")
}

// MergeBase returns the best common ancestor of two commits.
func MergeBase(ctx context.Context, a, b string) (string, error) {
	out, err := git(ctx, "merge-base", a, b)
	return strings.TrimSpace(out), err
}

// Tip is the commit at the tip of a branch.
type Tip struct {
	OID, Subject string
	Time         time.Time
}

// Tips returns the tip of each of the branches that exists, by name.
func Tips(ctx context.Context, branches []string) (map[string]Tip, error) {
	tips := map[string]Tip{}
	if len(branches) == 0 {
		return tips, nil
	}
	args := []string{"for-each-ref", "--format=%(refname)%00%(objectname)%00%(committerdate:unix)%00%(contents:subject)"}
	for _, b := range branches {
		args = append(args, branchRefs+b)
	}
	out, err := git(ctx, args...)
	if err != nil {
		return nil, err
	}
	for line := range strings.Lines(out) {
		f := strings.SplitN(strings.TrimSuffix(line, "\n"), "\x00", 4)
		if len(f) != 4 {
			continue
		}
		unix, _ := strconv.ParseInt(f[2], 10, 64)
		// A name is a prefix pattern, so it matches the branches under it too.
		tips[strings.TrimPrefix(f[0], branchRefs)] = Tip{OID: f[1], Subject: f[3], Time: time.Unix(unix, 0)}
	}
	return tips, nil
}

// ConfigBool returns git config key as a boolean, false when it is unset.
func ConfigBool(ctx context.Context, key string) (bool, error) {
	out, err := git(ctx, "config", "--type=bool", "--get", key)
	if exitCode(err) == 1 {
		return false, nil
	}
	return strings.TrimSpace(out) == "true", err
}

// HasStaged reports whether the index has changes to commit.
func HasStaged(ctx context.Context) (bool, error) {
	_, err := git(ctx, "diff", "--cached", "--quiet")
	if exitCode(err) == 1 {
		return true, nil
	}
	return false, err
}
