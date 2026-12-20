package commands

import (
	"context"
	"strings"

	"github.com/google/go-github/v93/github"

	"github.com/kosuke9809/ghm/internal/auth"
	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/repo"
)

// client returns a GitHub API client holding git's credential for base.
func (a *app) client(ctx context.Context, base repo.Repo) (*github.Client, error) {
	return a.clientAs(ctx, account(ctx, base))
}

// clientAs returns a GitHub API client holding git's credential for the
// account username, or for git's default account when username is "".
func (a *app) clientAs(ctx context.Context, username string) (*github.Client, error) {
	tok, err := auth.Fill(ctx, auth.Request{Host: "github.com", Username: username})
	if err != nil {
		return nil, err
	}
	return ghclient.New(tok, a.cfg.ClientOptions...)
}

// anyClient returns a GitHub API client for a command that needs no
// repository. Inside a git repository it holds the credential of the base
// repository's account, so that ghm and git push act as the same user.
func (a *app) anyClient(ctx context.Context) (*github.Client, error) {
	username := ""
	if base, err := repo.Base(ctx, ""); err == nil {
		username = account(ctx, base)
	}
	return a.clientAs(ctx, username)
}

// account is the user@ of the remote that points at base, so that git is asked
// for the account that remote's URL names.
func account(ctx context.Context, base repo.Repo) string {
	remotes, _ := repo.Remotes(ctx)
	for _, r := range remotes {
		if r.Host == base.Host && strings.EqualFold(r.Owner, base.Owner) && strings.EqualFold(r.Repo, base.Name) && r.Username != "" {
			return r.Username
		}
	}
	return ""
}
