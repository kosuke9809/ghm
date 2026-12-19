package repo_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/kosuke9809/ghm/internal/repo"
)

func TestParseRemote(t *testing.T) {
	gh := func(owner, name, user string) repo.Remote {
		return repo.Remote{Name: "origin", Host: "github.com", Owner: owner, Repo: name, Username: user}
	}
	for _, tc := range []struct {
		url  string
		want repo.Remote
		ok   bool
	}{
		{"https://github.com/o/r.git", gh("o", "r", ""), true},
		{"https://github.com/o/r", gh("o", "r", ""), true},
		{"https://github.com/o/r/", gh("o", "r", ""), true},
		{"https://alice@github.com/o/r.git", gh("o", "r", "alice"), true},
		{"https://alice:hunter2@github.com/o/r.git", gh("o", "r", "alice"), true},
		{"https://GitHub.com/o/r", gh("o", "r", ""), true},
		{"git@github.com:o/r.git", gh("o", "r", ""), true},
		{"github.com:o/r", gh("o", "r", ""), true},
		{"ssh://git@github.com/o/r.git", gh("o", "r", ""), true},
		{"ssh://git@ssh.github.com:443/o/r.git", gh("o", "r", ""), true},
		{"git+ssh://git@github.com/o/r", gh("o", "r", ""), true},
		{"https://ghe.example.com/o/r.git", repo.Remote{Name: "origin", Host: "ghe.example.com", Owner: "o", Repo: "r"}, true},
		{"git@gitlab.com:o/r.git", repo.Remote{Name: "origin", Host: "gitlab.com", Owner: "o", Repo: "r"}, true},
		{"https://github.com/o", repo.Remote{}, false},
		{"https://github.com/o/r/pulls", repo.Remote{}, false},
		{"file:///srv/git/r.git", repo.Remote{}, false},
		{"/srv/git/r.git", repo.Remote{}, false},
		{"../r", repo.Remote{}, false},
		{"./dir:o/r", repo.Remote{}, false},
	} {
		got, ok := repo.ParseRemote("origin", tc.url)
		if ok != tc.ok || got != tc.want {
			t.Errorf("ParseRemote(%q) = %+v, %v; want %+v, %v", tc.url, got, ok, tc.want, tc.ok)
		}
	}
}

func TestResolveBase(t *testing.T) {
	remote := func(name, host, owner string) repo.Remote {
		return repo.Remote{Name: name, Host: host, Owner: owner, Repo: "r"}
	}
	origin := remote("origin", "github.com", "me")
	upstream := remote("upstream", "github.com", "up")
	github := remote("github", "github.com", "gh")
	alice := remote("alice", "github.com", "alice")
	gitlab := remote("gitlab", "gitlab.com", "me")
	ghe := remote("origin", "ghe.example.com", "corp")
	gh := func(owner, name string) repo.Repo { return repo.Repo{Host: "github.com", Owner: owner, Name: name} }

	for _, tc := range []struct {
		name       string
		remotes    []repo.Remote
		configured string
		flag       string
		want       repo.Repo
		wantErr    error
		candidates []repo.Remote
	}{
		{name: "flag wins", remotes: []repo.Remote{origin}, configured: "cfg/r", flag: "flag/r", want: gh("flag", "r")},
		{name: "flag with host", flag: "github.com/flag/r", want: gh("flag", "r")},
		{name: "flag on other host", flag: "ghe.example.com/o/r", wantErr: repo.ErrUnsupportedHost},
		{name: "flag malformed", flag: "just-a-name", wantErr: repo.ErrInvalidRepo},
		{name: "flag with empty part", flag: "o/", wantErr: repo.ErrInvalidRepo},
		{name: "configured beats remotes", remotes: []repo.Remote{origin, upstream}, configured: "cfg/r", want: gh("cfg", "r")},
		{name: "configured malformed", configured: "a/b/c/d", wantErr: repo.ErrInvalidRepo},
		{name: "single GitHub remote", remotes: []repo.Remote{origin}, want: gh("me", "r")},
		{name: "single GitHub remote among others", remotes: []repo.Remote{gitlab, alice}, want: gh("alice", "r")},
		{
			name:       "several GitHub remotes",
			remotes:    []repo.Remote{alice, origin, github, upstream, gitlab},
			candidates: []repo.Remote{upstream, github, origin, alice},
		},
		{
			name:       "fork with upstream",
			remotes:    []repo.Remote{origin, upstream},
			candidates: []repo.Remote{upstream, origin},
		},
		{name: "only non-GitHub remotes", remotes: []repo.Remote{ghe}, wantErr: repo.ErrUnsupportedHost},
		{name: "no remotes", wantErr: repo.ErrNoGitHubRemote},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := repo.ResolveBase(tc.remotes, tc.configured, tc.flag)

			var amb *repo.AmbiguousError
			switch {
			case tc.candidates != nil:
				if !errors.As(err, &amb) {
					t.Fatalf("err = %v, want *AmbiguousError", err)
				}
				if !reflect.DeepEqual(amb.Candidates, tc.candidates) {
					t.Errorf("candidates = %+v, want %+v", amb.Candidates, tc.candidates)
				}
			case tc.wantErr != nil:
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
			case err != nil:
				t.Fatal(err)
			case got != tc.want:
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}
