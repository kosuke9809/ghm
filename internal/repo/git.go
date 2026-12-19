package repo

import (
	"bytes"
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
	out, err := git(ctx, "config", "--get", baseRepoKey)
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
