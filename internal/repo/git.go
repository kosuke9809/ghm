package repo

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// Base resolves the base repository of the git repository in the current
// directory. A non-empty flag needs no git repository at all.
func Base(ctx context.Context, flag string) (Repo, error) {
	if flag != "" {
		return ResolveBase(nil, "", flag)
	}
	configured, err := ConfiguredBase(ctx)
	if err != nil {
		return Repo{}, err
	}
	remotes, err := Remotes(ctx)
	if err != nil {
		return Repo{}, err
	}
	return ResolveBase(remotes, configured, "")
}

const baseRepoKey = "ghm.base-repo"

// ConfiguredBase returns git config ghm.base-repo, or "" when it is unset.
func ConfiguredBase(ctx context.Context) (string, error) {
	if err := requireRepository(ctx); err != nil {
		return "", err
	}
	return configValue(ctx, baseRepoKey)
}

// configValue returns git config key, or "" when it is unset.
func configValue(ctx context.Context, key string) (string, error) {
	out, err := git(ctx, "config", "--get", key)
	if exitCode(err) == 1 {
		return "", nil
	}
	return strings.TrimSpace(out), err
}

// SetConfiguredBase records r as the base repository in the repository's own
// git config.
func SetConfiguredBase(ctx context.Context, r Repo) error {
	if err := requireRepository(ctx); err != nil {
		return err
	}
	_, err := git(ctx, "config", "--local", baseRepoKey, r.String())
	return err
}

// UnsetConfiguredBase removes ghm.base-repo from the repository's own git
// config, and reports whether there was one to remove.
func UnsetConfiguredBase(ctx context.Context) (bool, error) {
	if err := requireRepository(ctx); err != nil {
		return false, err
	}
	_, err := git(ctx, "config", "--local", "--unset", baseRepoKey)
	if exitCode(err) == 5 {
		return false, nil
	}
	return err == nil, err
}

// ErrDetachedHead means HEAD points at a commit rather than a branch.
var ErrDetachedHead = errors.New("HEAD is detached, so there is no current branch")

// CurrentBranch returns the name of the branch HEAD points at.
func CurrentBranch(ctx context.Context) (string, error) {
	if err := requireRepository(ctx); err != nil {
		return "", err
	}
	out, err := git(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
	if exitCode(err) == 1 {
		return "", ErrDetachedHead
	}
	return strings.TrimSpace(out), err
}

// Root returns the top directory of the git repository in the current
// directory.
func Root(ctx context.Context) (string, error) {
	if err := requireRepository(ctx); err != nil {
		return "", err
	}
	out, err := git(ctx, "rev-parse", "--show-toplevel")
	return strings.TrimSpace(out), err
}

// BranchConfig is where git pulls a branch from and pushes it to. A remote is
// a name or a URL, and Merge is a full ref name there.
type BranchConfig struct{ Remote, PushRemote, Merge string }

func ReadBranchConfig(ctx context.Context, branch string) (BranchConfig, error) {
	var c BranchConfig
	for key, value := range map[string]*string{"remote": &c.Remote, "pushRemote": &c.PushRemote, "merge": &c.Merge} {
		var err error
		if *value, err = configValue(ctx, "branch."+branch+"."+key); err != nil {
			return BranchConfig{}, err
		}
	}
	return c, nil
}

// PushTarget returns the remote that git push sends branch to and the
// branch's name there: branch.<b>.pushRemote, else remote.pushDefault, else
// the upstream's branch.<b>.remote. On the upstream's remote the name is the
// upstream's, from branch.<b>.merge; elsewhere it is branch. remote is ""
// when none is configured.
func PushTarget(ctx context.Context, branch string) (remote, name string, err error) {
	var values [3]string
	for i, key := range []string{"branch." + branch + ".pushRemote", "remote.pushDefault", "branch." + branch + ".remote"} {
		if values[i], err = configValue(ctx, key); err != nil {
			return "", "", err
		}
	}
	upstream := values[2]
	if upstream == "." {
		upstream = ""
	}
	remote = cmp.Or(values[0], values[1], upstream)
	name = branch
	if remote != "" && remote == upstream {
		merge, err := configValue(ctx, "branch."+branch+".merge")
		if err != nil {
			return "", "", err
		}
		if merge != "" {
			name = strings.TrimPrefix(merge, "refs/heads/")
		}
	}
	return remote, name, nil
}

// Commit is a commit's subject and the rest of its message.
type Commit struct {
	Title, Body string
}

// Commits lists the commits in head that base lacks, newest first, leaving
// out those base has an equivalent of, as gh pr create --fill does.
func Commits(ctx context.Context, base, head string) ([]Commit, error) {
	out, err := git(ctx, "-c", "log.showSignature=false", "log", "--format=%s%x00%b%x1e", "--cherry", base+"..."+head)
	if err != nil {
		return nil, err
	}
	var commits []Commit
	for record := range strings.SplitSeq(out, "\x1e") {
		if record = strings.TrimLeft(record, "\n"); record != "" {
			title, body, _ := strings.Cut(record, "\x00")
			commits = append(commits, Commit{title, strings.TrimSpace(body)})
		}
	}
	return commits, nil
}

// Rev returns the commit that ref names.
func Rev(ctx context.Context, ref string) (string, error) {
	out, err := git(ctx, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	return strings.TrimSpace(out), err
}

// IsAncestor reports whether commit is in the history of descendant, or is
// it. It is false when git does not have descendant.
func IsAncestor(ctx context.Context, commit, descendant string) bool {
	_, err := git(ctx, "merge-base", "--is-ancestor", commit, descendant)
	return err == nil
}

func requireRepository(ctx context.Context) error {
	_, err := git(ctx, "rev-parse", "--git-dir")
	if exitCode(err) != 0 {
		return ErrNotGitRepository
	}
	return err
}

func exitCode(err error) int {
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return exitErr.ExitCode()
	}
	return 0
}

// Remotes lists the remotes of the git repository in the current directory
// whose fetch URLs point at an owner/repo path.
func Remotes(ctx context.Context) ([]Remote, error) {
	if err := requireRepository(ctx); err != nil {
		return nil, err
	}
	out, err := git(ctx, "remote", "-v")
	if err != nil {
		return nil, err
	}
	var remotes []Remote
	for line := range strings.Lines(out) {
		name, rest, _ := strings.Cut(strings.TrimRight(line, "\n"), "\t")
		if rawURL, ok := strings.CutSuffix(rest, " (fetch)"); ok {
			if r, ok := ParseRemote(name, rawURL); ok {
				remotes = append(remotes, r)
			}
		}
	}
	return remotes, nil
}

func git(ctx context.Context, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "git", args...).Output()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
		err = fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, bytes.TrimSpace(exitErr.Stderr))
	} else if err != nil {
		err = fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return string(out), err
}
