package output_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/kosuke9809/ghm/internal/auth"
	"github.com/kosuke9809/ghm/internal/auth/authtest"
	"github.com/kosuke9809/ghm/internal/config"
	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

const secret = "ghm-test-secret-7f3a9c"

func apiError(t *testing.T, status int, header http.Header, body string) error {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for k, v := range header {
			w.Header()[k] = v
		}
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	c, err := ghclient.New(authtest.Token(t, secret), ghclient.WithURLs(srv.URL+"/", srv.URL+"/"))
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = c.Repositories.Get(t.Context(), "o", "r")
	if err == nil {
		t.Fatal("request succeeded")
	}
	return err
}

func TestClassifyAPIResponses(t *testing.T) {
	sso := "https://github.com/orgs/acme/sso?authorization_request=abc"
	tests := []struct {
		name   string
		status int
		header http.Header
		body   string
		code   output.ExitCode
		kind   string
		extra  map[string]any
	}{
		{"bad credential", 401, nil, `{"message":"Bad credentials"}`, output.Unauthorized, "unauthorized", nil},
		{"sso", 403, http.Header{"X-Github-Sso": {"required; url=" + sso}}, `{"message":"SSO"}`, output.Forbidden, "sso_required",
			map[string]any{"org": "acme", "url": sso}},
		{"missing permission", 403, http.Header{"X-Accepted-Github-Permissions": {"contents=read"}, "X-Oauth-Scopes": {"gist"}}, `{}`,
			output.Forbidden, "missing_scope", map[string]any{"accepted_permissions": "contents=read", "token_scopes": "gist"}},
		{"forbidden without headers", 403, nil, `{}`, output.Forbidden, "missing_scope", nil},
		{"not found", 404, nil, `{"message":"Not Found"}`, output.NotFound, "not_found", nil},
		{"primary rate limit", 403, http.Header{"X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset": {"1700000000"}}, `{}`,
			output.RateLimited, "rate_limited", map[string]any{"reset": "2023-11-14T22:13:20Z"}},
		{"secondary rate limit", 429, http.Header{"Retry-After": {"30"}},
			`{"message":"slow down","documentation_url":"https://docs.github.com/rest/using-the-rest-api/rate-limits-for-the-rest-api#about-secondary-rate-limits"}`,
			output.RateLimited, "rate_limited", map[string]any{"retry_after_seconds": 30}},
		{"validation failed", 422, nil,
			`{"message":"Validation Failed","errors":[{"resource":"PullRequest","code":"custom","message":"No commits between main and main"}]}`,
			output.Usage, "validation_failed", nil},
		{"server error", 500, nil, `{}`, output.Unexpected, "unexpected", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := output.Classify(apiError(t, tt.status, tt.header, tt.body))

			if got.Code != tt.code || got.Kind != tt.kind {
				t.Errorf("got %d %s, want %d %s", got.Code, got.Kind, tt.code, tt.kind)
			}
			if !reflect.DeepEqual(got.Extra, tt.extra) {
				t.Errorf("extra = %#v, want %#v", got.Extra, tt.extra)
			}
		})
	}
}

func TestClassifyGraphQLErrors(t *testing.T) {
	tests := []struct {
		errType string
		code    output.ExitCode
		kind    string
	}{
		{"NOT_FOUND", output.NotFound, "not_found"},
		{"FORBIDDEN", output.Forbidden, "missing_scope"},
		{"INSUFFICIENT_SCOPES", output.Forbidden, "missing_scope"},
		{"UNPROCESSABLE", output.Usage, "validation_failed"},
		{"RATE_LIMITED", output.RateLimited, "rate_limited"},
		{"INTERNAL", output.Unexpected, "unexpected"},
	}
	for _, tt := range tests {
		t.Run(tt.errType, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `{"data":null,"errors":[{"type":%q,"message":"m"}]}`, tt.errType)
			}))
			t.Cleanup(srv.Close)
			c, err := ghclient.New(authtest.Token(t, secret), ghclient.WithURLs(srv.URL+"/", srv.URL+"/"))
			if err != nil {
				t.Fatal(err)
			}

			got := output.Classify(ghclient.GraphQL(t.Context(), c, "{}", nil, &struct{}{}))

			if got.Code != tt.code || got.Kind != tt.kind || got.Message != "m" {
				t.Errorf("got %d %s %q, want %d %s", got.Code, got.Kind, got.Message, tt.code, tt.kind)
			}
		})
	}
}

func TestClassifyHintNamesTheMissingPermission(t *testing.T) {
	err := apiError(t, 403, http.Header{"X-Accepted-Github-Permissions": {"pull_requests=write"}}, `{}`)

	if got := output.Classify(err).Hint; !strings.Contains(got, "pull_requests=write") {
		t.Errorf("hint = %q, want the accepted permission", got)
	}
}

func TestClassifyKnownErrors(t *testing.T) {
	usage := output.UsageError("bad flag", "")
	tests := []struct {
		name string
		err  error
		code output.ExitCode
		kind string
	}{
		{"no credential", fmt.Errorf("doctor: %w", auth.ErrNoCredential), output.Unauthorized, "no_credential"},
		{"ambiguous", &repo.AmbiguousError{Candidates: []repo.Remote{{Owner: "a", Repo: "r"}, {Owner: "b", Repo: "r"}}}, output.Usage, "ambiguous_repo"},
		{"no remote", repo.ErrNoGitHubRemote, output.Usage, "no_github_remote"},
		{"invalid repo", fmt.Errorf("%w, got %q", repo.ErrInvalidRepo, "x"), output.Usage, "invalid_repo"},
		{"unsupported host", repo.ErrUnsupportedHost, output.Usage, "unsupported_host"},
		{"disallowed host", ghclient.ErrDisallowedHost, output.Usage, "disallowed_host"},
		{"redirect to another host", fmt.Errorf("%w: logs.example", ghclient.ErrCrossHostRedirect), output.Unexpected, "redirect_refused"},
		{"preset authorization", ghclient.ErrPresetAuthorization, output.Usage, "authorization_header"},
		{"invalid config", fmt.Errorf("%w: /x/.ghm.yml: bad", config.ErrInvalid), output.Usage, "invalid_config"},
		{"already classified", fmt.Errorf("wrapped: %w", usage), output.Usage, "usage"},
		{"anything else", errors.New("boom"), output.Unexpected, "unexpected"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := output.Classify(tt.err)

			if got.Code != tt.code || got.Kind != tt.kind {
				t.Errorf("got %d %s, want %d %s", got.Code, got.Kind, tt.code, tt.kind)
			}
		})
	}
}

func TestClassifyListsAmbiguousCandidates(t *testing.T) {
	err := &repo.AmbiguousError{Candidates: []repo.Remote{{Name: "upstream", Owner: "up", Repo: "r"}, {Name: "origin", Owner: "me", Repo: "r"}}}

	got := output.Classify(err).Extra["candidates"]

	if want := []string{"up/r", "me/r"}; !reflect.DeepEqual(got, want) {
		t.Errorf("candidates = %v, want %v", got, want)
	}
}

func TestPrintErrorAsJSON(t *testing.T) {
	var buf bytes.Buffer
	e := &output.Error{Code: output.Forbidden, Kind: "sso_required", Message: "m", Hint: "h", Extra: map[string]any{"org": "acme"}}

	output.PrintError(&buf, e, true)

	var got map[string]map[string]any
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("%v: %s", err, buf.Bytes())
	}
	want := map[string]map[string]any{"error": {"code": 4.0, "kind": "sso_required", "message": "m", "hint": "h", "org": "acme"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestPrintErrorForHumans(t *testing.T) {
	var buf bytes.Buffer

	output.PrintError(&buf, &output.Error{Code: output.NotFound, Kind: "not_found", Message: "no such repo", Hint: "check the name"}, false)

	if got, want := buf.String(), "no such repo\nhint: check the name\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestPrintErrorDropsOnlyTheQueriesOfURLsInTheMessage(t *testing.T) {
	hint := "authorize it: https://github.com/orgs/acme/sso?authorization_request=abc"
	for message, want := range map[string]string{
		`Get "https://h.example/a.txt?se=1&sig=x%2By": refused`:            `Get "https://h.example/a.txt": refused`,
		`GET https://api.github.com/repos/o/r/pulls?page=2: 404 Not Found`: `GET https://api.github.com/repos/o/r/pulls: 404 Not Found`,
		`parse "/%zz b?sig=x y": invalid URL escape "%zz"`:                 `parse "/%zz b": invalid URL escape "%zz"`,
		`is this "a/b" right? yes`:                                         `is this "a/b" right? yes`,
	} {
		for _, asJSON := range []bool{false, true} {
			var buf bytes.Buffer

			output.PrintError(&buf, &output.Error{Message: message, Hint: hint}, asJSON)

			got := strings.TrimSuffix(buf.String(), "\nhint: "+hint+"\n")
			if asJSON {
				var e struct {
					Error struct{ Message, Hint string }
				}
				if err := json.Unmarshal(buf.Bytes(), &e); err != nil || e.Error.Hint != hint {
					t.Fatalf("%v: %s", err, buf.Bytes())
				}
				got = e.Error.Message
			}
			if got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		}
	}
}

func TestRenderedAuthFailuresHideTheSecret(t *testing.T) {
	rejected := apiError(t, 401, nil, `{"message":"Bad credentials"}`)
	authtest.Git(t, "#!/bin/sh\ncat >/dev/null\n[ \"$1\" = get ] && echo password="+secret+"\n")
	_, noUsername := auth.Fill(t.Context(), auth.Request{Host: "github.com"})
	if !errors.Is(noUsername, auth.ErrNoCredential) {
		t.Fatalf("err = %v, want ErrNoCredential", noUsername)
	}

	for _, err := range []error{rejected, noUsername} {
		for _, asJSON := range []bool{false, true} {
			var buf bytes.Buffer
			e := output.Classify(err)
			output.PrintError(&buf, e, asJSON)
			if strings.Contains(buf.String(), secret) || strings.Contains(fmt.Sprintf("%+v %#v", e, e), secret) {
				t.Errorf("secret leaked: %s", buf.String())
			}
			if e.Code != output.Unauthorized {
				t.Errorf("code = %d, want %d", e.Code, output.Unauthorized)
			}
		}
	}
}
