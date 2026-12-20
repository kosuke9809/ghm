package repo

import (
	"context"
	"os"
	"os/exec"
	"strings"
)

// Conflicts lists the files that conflict when the commits base and head are
// merged. ok is false when git cannot tell, because it does not have both
// commits or is older than 2.38. It changes nothing: git merge-tree writes the
// merged files as objects, so they go to a directory that is then removed, and
// git may not fetch what a partial clone lacks.
func Conflicts(ctx context.Context, base, head string) (files []string, ok bool) {
	objects, err := git(ctx, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return nil, false
	}
	scratch, err := os.MkdirTemp("", "ghm-merge-")
	if err != nil {
		return nil, false
	}
	defer os.RemoveAll(scratch)
	cmd := exec.CommandContext(ctx, "git", "merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", base, head)
	alternates := strings.TrimSuffix(objects, "\n")
	if more := os.Getenv("GIT_ALTERNATE_OBJECT_DIRECTORIES"); more != "" {
		alternates += string(os.PathListSeparator) + more
	}
	cmd.Env = append(os.Environ(), "GIT_OBJECT_DIRECTORY="+scratch, "GIT_ALTERNATE_OBJECT_DIRECTORIES="+alternates,
		"GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=none")
	out, err := cmd.Output()
	// It prints the merged tree and then each file, and exits 1 when there are
	// any. An unknown commit also exits 1, but prints nothing.
	fields := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if fields[0] == "" || (err != nil && exitCode(err) != 1) {
		return nil, false
	}
	return fields[1:], true
}
