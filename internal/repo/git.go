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
	configured, err := git(ctx, "config", "--get", "ghm.base-repo")
	var exitErr *exec.ExitError
	if err != nil && !(errors.As(err, &exitErr) && exitErr.ExitCode() == 1) {
		return Repo{}, err
	}
	remotes, err := Remotes(ctx)
	if err != nil {
		return Repo{}, err
	}
	return ResolveBase(remotes, strings.TrimSpace(configured), "")
}

// Remotes lists the remotes of the git repository in the current directory
// whose fetch URLs point at an owner/repo path.
func Remotes(ctx context.Context) ([]Remote, error) {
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
