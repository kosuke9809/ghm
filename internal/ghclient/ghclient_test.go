package ghclient_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-github/v93/github"

	"github.com/kosuke9809/ghm/internal/auth/authtest"
	"github.com/kosuke9809/ghm/internal/ghclient"
)

const secret = "ghm-test-secret-7f3a9c"

type server struct {
	*httptest.Server
	mu   sync.Mutex
	reqs []*http.Request
}

func newServer(t *testing.T, handler http.HandlerFunc) *server {
	t.Helper()
	s := &server{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.reqs = append(s.reqs, r)
		s.mu.Unlock()
		if handler != nil {
			handler(w, r)
			return
		}
		fmt.Fprint(w, `{"login":"alice"}`)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *server) requests() []*http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reqs
}

func newClient(t *testing.T, api, uploads *server, opts ...ghclient.Option) *github.Client {
	t.Helper()
	c, err := ghclient.New(authtest.Token(t, secret), append([]ghclient.Option{ghclient.WithURLs(api.URL+"/", uploads.URL+"/")}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func assertNoSecret(t *testing.T, err error) {
	t.Helper()
	for _, s := range []string{err.Error(), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err)} {
		if strings.Contains(s, secret) {
			t.Errorf("secret leaked: %s", s)
		}
	}
}

func TestTokenFromGitReachesAPIAndUploadHosts(t *testing.T) {
	api, uploads := newServer(t, nil), newServer(t, nil)
	c := newClient(t, api, uploads)

	if _, _, err := c.Users.Get(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	req, err := c.NewUploadRequest(t.Context(), "upload", strings.NewReader("x"), 1, "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Do(req, nil); err != nil {
		t.Fatal(err)
	}

	for name, s := range map[string]*server{"api": api, "uploads": uploads} {
		reqs := s.requests()
		if len(reqs) != 1 {
			t.Fatalf("%s got %d requests, want 1", name, len(reqs))
		}
		if got, want := reqs[0].Header.Get("Authorization"), "Bearer "+secret; got != want {
			t.Errorf("%s Authorization = %q, want %q", name, got, want)
		}
	}
}

func TestOtherHostGetsNothing(t *testing.T) {
	other := newServer(t, nil)
	redirector := func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/user", http.StatusFound)
	}
	for _, tc := range []struct {
		name string
		api  http.HandlerFunc
		url  string
	}{
		{"absolute URL", nil, other.URL + "/user"},
		{"redirect from API", redirector, "user"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newServer(t, tc.api)
			c := newClient(t, api, api)
			req, err := c.NewRequest(t.Context(), "GET", tc.url, nil)
			if err != nil {
				t.Fatal(err)
			}

			_, err = c.Do(req, nil)

			if !errors.Is(err, ghclient.ErrDisallowedHost) {
				t.Fatalf("err = %v, want ErrDisallowedHost", err)
			}
			assertNoSecret(t, err)
			if n := len(other.requests()); n != 0 {
				t.Errorf("other host got %d requests", n)
			}
		})
	}
}

func TestDefaultClientRefusesNonGitHubHost(t *testing.T) {
	c, err := ghclient.New(authtest.Token(t, secret))
	if err != nil {
		t.Fatal(err)
	}
	req, err := c.NewRequest(t.Context(), "GET", "https://example.invalid/user", nil)
	if err != nil {
		t.Fatal(err)
	}

	_, err = c.Do(req, nil)

	if !errors.Is(err, ghclient.ErrDisallowedHost) {
		t.Fatalf("err = %v, want ErrDisallowedHost", err)
	}
}

func TestPresetAuthorizationIsRefused(t *testing.T) {
	api := newServer(t, nil)
	c := newClient(t, api, api)
	req, err := c.NewRequest(t.Context(), "GET", "user", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "token caller-supplied")

	_, err = c.Do(req, nil)

	if !errors.Is(err, ghclient.ErrPresetAuthorization) {
		t.Fatalf("err = %v, want ErrPresetAuthorization", err)
	}
	assertNoSecret(t, err)
	if n := len(api.requests()); n != 0 {
		t.Errorf("API got %d requests", n)
	}
}

func TestErrorResponseDoesNotCarryToken(t *testing.T) {
	api := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
	})
	c := newClient(t, api, api)

	_, _, err := c.Users.Get(t.Context(), "")

	var errResp *github.ErrorResponse
	if !errors.As(err, &errResp) {
		t.Fatalf("err = %v, want *github.ErrorResponse", err)
	}
	if got := api.requests()[0].Header.Get("Authorization"); !strings.Contains(got, secret) {
		t.Fatalf("API got Authorization %q, so this test would prove nothing", got)
	}
	assertNoSecret(t, err)
	if dump := fmt.Sprintf("%+v", *errResp.Response.Request); strings.Contains(dump, secret) {
		t.Errorf("request in error carries the secret: %s", dump)
	}
}

func TestAPIVersion(t *testing.T) {
	api := newServer(t, nil)
	c := newClient(t, api, api, ghclient.WithAPIVersion("2026-03-10"))

	if _, _, err := c.Users.Get(t.Context(), ""); err != nil {
		t.Fatal(err)
	}

	if got := api.requests()[0].Header.Get("X-GitHub-Api-Version"); got != "2026-03-10" {
		t.Errorf("X-GitHub-Api-Version = %q, want 2026-03-10", got)
	}
}
