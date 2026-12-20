// Package repo works out the base repository (対象リポジトリ) from git
// remotes, git config ghm.base-repo, and the -R flag.
package repo

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

const gitHubHost = "github.com"

type Repo struct {
	Host  string
	Owner string
	Name  string
}

func (r Repo) String() string { return r.Owner + "/" + r.Name }

// Remote is a git remote whose URL points at an owner/repo path. Username is
// the user@ part of an HTTPS URL. It is empty for SSH, where the user is the
// SSH login rather than the GitHub account.
type Remote struct {
	Name     string
	Host     string
	Owner    string
	Repo     string
	Username string
}

var (
	ErrUnsupportedHost  = errors.New("only github.com is supported")
	ErrNoGitHubRemote   = errors.New("no github.com remote found; pass -R owner/repo")
	ErrInvalidRepo      = errors.New("expected [HOST/]OWNER/REPO")
	ErrNotGitRepository = errors.New("not inside a git repository; run ghm in one or pass -R owner/repo")
)

// AmbiguousError means more than one GitHub remote could be the base
// repository. Candidates are ordered upstream, github, origin, then the rest.
type AmbiguousError struct {
	Candidates []Remote
}

func (e *AmbiguousError) Error() string {
	names := make([]string, len(e.Candidates))
	for i, r := range e.Candidates {
		names[i] = fmt.Sprintf("%s (%s/%s)", r.Name, r.Owner, r.Repo)
	}
	return "cannot choose the base repository from remotes " + strings.Join(names, ", ") +
		": run `ghm repo set-default owner/repo` or pass -R owner/repo"
}

// ParseRemote parses an HTTPS, ssh:// or scp-style (git@host:owner/repo) URL.
// It reports false for anything else, such as a local path.
func ParseRemote(name, rawURL string) (Remote, bool) {
	r := Remote{Name: name}
	var path string
	if strings.Contains(rawURL, "://") {
		u, err := url.Parse(rawURL)
		if err != nil {
			return Remote{}, false
		}
		switch u.Scheme {
		case "https", "http":
			r.Username = u.User.Username()
		case "ssh", "git+ssh":
		default:
			return Remote{}, false
		}
		r.Host, path = u.Hostname(), u.Path
	} else if hostPart, p, ok := strings.Cut(rawURL, ":"); ok && !strings.Contains(hostPart, "/") {
		r.Host, path = hostPart[strings.LastIndex(hostPart, "@")+1:], p
	}

	r.Host = strings.ToLower(r.Host)
	if strings.HasSuffix(r.Host, "."+gitHubHost) {
		r.Host = gitHubHost
	}
	owner, repoName, _ := strings.Cut(strings.TrimSuffix(strings.Trim(path, "/"), ".git"), "/")
	if r.Host == "" || owner == "" || repoName == "" || strings.Contains(repoName, "/") {
		return Remote{}, false
	}
	r.Owner, r.Repo = owner, repoName
	return r, true
}

// ResolveBase picks the base repository: flag (-R), then configured
// (ghm.base-repo), then the only github.com remote.
func ResolveBase(remotes []Remote, configured, flag string) (Repo, error) {
	switch {
	case flag != "":
		return Parse(flag)
	case configured != "":
		return Parse(configured)
	}

	gh := GitHubRemotes(remotes)
	switch len(gh) {
	case 0:
		if len(remotes) > 0 {
			return Repo{}, fmt.Errorf("%w: remote %s points at %s", ErrUnsupportedHost, remotes[0].Name, remotes[0].Host)
		}
		return Repo{}, ErrNoGitHubRemote
	case 1:
		return Repo{Host: gitHubHost, Owner: gh[0].Owner, Name: gh[0].Repo}, nil
	}
	return Repo{}, &AmbiguousError{Candidates: gh}
}

// GitHubRemotes returns the github.com remotes ordered upstream, github,
// origin, then the rest.
func GitHubRemotes(remotes []Remote) []Remote {
	var gh []Remote
	for _, r := range remotes {
		if r.Host == gitHubHost {
			gh = append(gh, r)
		}
	}
	slices.SortStableFunc(gh, func(a, b Remote) int { return cmp.Compare(rank(a.Name), rank(b.Name)) })
	return gh
}

// FindRemote returns the one of remotes named remote or, when remote is a URL,
// the remote it would be, without a name.
func FindRemote(remotes []Remote, remote string) (Remote, bool) {
	if i := slices.IndexFunc(remotes, func(r Remote) bool { return r.Name == remote }); i >= 0 {
		return remotes[i], true
	}
	return ParseRemote("", remote)
}

// Is reports whether r points at base.
func (r Remote) Is(base Repo) bool {
	return r.Host == base.Host && strings.EqualFold(r.Owner, base.Owner) && strings.EqualFold(r.Repo, base.Name)
}

func rank(remote string) int {
	if i := slices.Index([]string{"upstream", "github", "origin"}, remote); i >= 0 {
		return i
	}
	return 3
}

// Parse parses [HOST/]OWNER/REPO, where HOST can only be github.com.
func Parse(s string) (Repo, error) {
	parts := strings.Split(s, "/")
	if len(parts) == 2 {
		parts = append([]string{gitHubHost}, parts...)
	}
	if len(parts) != 3 || slices.Contains(parts, "") {
		return Repo{}, fmt.Errorf("%w, got %q", ErrInvalidRepo, s)
	}
	if host := strings.ToLower(parts[0]); host != gitHubHost {
		return Repo{}, fmt.Errorf("%w: %s", ErrUnsupportedHost, host)
	}
	return Repo{Host: gitHubHost, Owner: parts[1], Name: parts[2]}, nil
}
