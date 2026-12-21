package repo

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
)

// Run runs a git command that changes the repository, and returns what it
// wrote to stderr. Like auth.Fill, it never lets git ask for a login, and it
// never lets it open an editor.
func Run(ctx context.Context, args ...string) (string, error) {
	return RunEnv(ctx, nil, args...)
}

// RunEnv is Run with env added to git's environment, over what is there.
func RunEnv(ctx context.Context, env []string, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = append(append(os.Environ(), "GCM_INTERACTIVE=never", "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "GIT_EDITOR=:"), env...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	message := strings.TrimSpace(stderr.String())
	if err != nil {
		// git says some of its refusals on stdout only.
		message = cmp.Or(message, strings.TrimSpace(stdout.String()))
		err = fmt.Errorf("git %s: %w: %s", args[0], err, message)
	}
	return message, err
}

// ValidRef reports whether ref is a full ref name that git takes.
func ValidRef(ctx context.Context, ref string) bool {
	_, err := git(ctx, "check-ref-format", ref)
	return err == nil
}

// ValidBranch reports whether git takes name for a local branch. Names such
// as -x, HEAD and @{-1} are not, though -x can be a branch on GitHub.
func ValidBranch(ctx context.Context, name string) bool {
	out, err := git(ctx, "check-ref-format", "--branch", name)
	return err == nil && strings.TrimSpace(out) == name
}

// maxLogin is the length of the longest GitHub login. Tokens are longer.
const maxLogin = 39

// CloneURL is the URL of r with the protocol and user of remote's, so that
// git authenticates to both as the same account. It leaves out a password or
// token in remote's URL. Without such a remote it is the HTTPS URL.
func CloneURL(ctx context.Context, remote string, r Repo) string {
	path := r.String() + ".git"
	out, err := git(ctx, "remote", "get-url", remote)
	raw := strings.TrimSpace(out)
	if err != nil {
		return "https://" + gitHubHost + "/" + path
	}
	if !strings.Contains(raw, "://") {
		host, _, _ := strings.Cut(raw, ":")
		return host + ":" + path
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "https://" + gitHubHost + "/" + path
	}
	if login := u.User.Username(); login != "" && len(login) <= maxLogin {
		u.User = url.User(login)
	} else {
		u.User = nil
	}
	u.Path, u.RawPath = "/"+path, ""
	return u.String()
}

// Worktree is one of the repository's worktrees. Branch is the branch that its
// HEAD is on, or "".
type Worktree struct{ Dir, Branch string }

// Worktrees lists the worktrees, the main one first.
func Worktrees(ctx context.Context) ([]Worktree, error) {
	out, err := git(ctx, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var all []Worktree
	for line := range strings.Lines(out) {
		line = strings.TrimSuffix(line, "\n")
		if dir, ok := strings.CutPrefix(line, "worktree "); ok {
			all = append(all, Worktree{Dir: dir})
		}
		if branch, ok := strings.CutPrefix(line, "branch refs/heads/"); ok && len(all) > 0 {
			all[len(all)-1].Branch = branch
		}
	}
	return all, nil
}

// WorktreeOf returns the directory of the worktree that has branch checked
// out, or "" when none has.
func WorktreeOf(ctx context.Context, branch string) (string, error) {
	all, err := Worktrees(ctx)
	if i := slices.IndexFunc(all, func(w Worktree) bool { return w.Branch == branch }); i >= 0 {
		return all[i].Dir, nil
	}
	return "", err
}
