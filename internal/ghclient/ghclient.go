// Package ghclient builds the GitHub API client. The token is sent only to the
// client's own API and upload hosts. A request to any other host fails before
// anything is sent.
package ghclient

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/go-github/v93/github"

	"github.com/kosuke9809/ghm/internal/auth"
)

var (
	ErrDisallowedHost      = errors.New("refusing to send credentials to a host other than the GitHub API")
	ErrPresetAuthorization = errors.New("refusing a request that already sets Authorization")
	// ErrCrossHostRedirect is the ErrDisallowedHost of a host that GitHub, not
	// the caller, chose.
	ErrCrossHostRedirect = fmt.Errorf("GitHub redirected to another host: %w", ErrDisallowedHost)
)

type Option func(*options)

type options struct {
	baseURL, uploadURL *string
	apiVersion         string
}

// WithURLs replaces api.github.com and uploads.github.com. The token follows
// the new hosts.
func WithURLs(baseURL, uploadURL string) Option {
	return func(o *options) { o.baseURL, o.uploadURL = &baseURL, &uploadURL }
}

// WithAPIVersion sends version as X-GitHub-Api-Version on every request,
// overriding go-github's default.
func WithAPIVersion(version string) Option {
	return func(o *options) { o.apiVersion = version }
}

func New(tok auth.Token, opts ...Option) (*github.Client, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	t := &transport{token: tok, apiVersion: o.apiVersion, allowed: map[string]bool{}}
	c, err := github.NewClient(github.WithTransport(t), github.WithURLs(o.baseURL, o.uploadURL))
	if err != nil {
		return nil, err
	}
	for _, raw := range []string{c.BaseURL(), c.UploadURL()} {
		u, err := url.Parse(raw)
		if err != nil {
			return nil, err
		}
		t.allowed[origin(u)] = true
	}
	return c, nil
}

type transport struct {
	token      auth.Token
	apiVersion string
	allowed    map[string]bool
}

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	var err error
	switch {
	case req.Header.Get("Authorization") != "":
		err = ErrPresetAuthorization
	case !t.allowed[origin(req.URL)]:
		refused := ErrDisallowedHost
		if req.Response != nil {
			refused = ErrCrossHostRedirect
		}
		err = fmt.Errorf("%w: %s", refused, req.URL.Host)
	}
	if err != nil {
		if req.Body != nil {
			req.Body.Close()
		}
		return nil, err
	}

	authed := req.Clone(req.Context())
	t.token.SetAuthHeader(authed)
	if t.apiVersion != "" {
		authed.Header.Set("X-GitHub-Api-Version", t.apiVersion)
	}
	resp, err := http.DefaultTransport.RoundTrip(authed)
	if resp != nil {
		resp.Request = req
	}
	return resp, err
}

func origin(u *url.URL) string {
	return strings.ToLower(u.Scheme + "://" + u.Host)
}
