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
	tok, err := auth.Fill(ctx, auth.Request{Host: "github.com", Username: account(ctx, base)})
	if err != nil {
		return nil, err
	}
	return ghclient.New(tok, a.cfg.ClientOptions...)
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
