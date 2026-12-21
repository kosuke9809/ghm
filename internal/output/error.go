// Package output prints command results as tables or JSON, and turns errors
// into exit codes and the messages, human or JSON, that go with them.
package output

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"

	"github.com/kosuke9809/ghm/internal/auth"
	"github.com/kosuke9809/ghm/internal/config"
	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/repo"
)

// SchemaVersion numbers the JSON shapes and the exit code table. It goes up
// only when a field or exit code is removed, renamed or changes meaning.
const SchemaVersion = 1

type ExitCode int

const (
	OK           ExitCode = 0
	Unexpected   ExitCode = 1
	Usage        ExitCode = 2
	Unauthorized ExitCode = 3
	Forbidden    ExitCode = 4
	NotFound     ExitCode = 5
	RateLimited  ExitCode = 6
	Conflict     ExitCode = 7
	CIFailed     ExitCode = 8
	Unmet        ExitCode = 9
	Pending      ExitCode = 10
	Timeout      ExitCode = 124
)

var ExitCodes = []struct {
	Code    ExitCode
	Meaning string
}{
	{OK, "success"},
	{Unexpected, "unexpected error"},
	{Usage, "usage error: a flag or value is missing or invalid, the base repository cannot be determined, or the request is not allowed"},
	{Unauthorized, "cannot authenticate: git has no credential, or GitHub rejected it (401)"},
	{Forbidden, "forbidden: the credential lacks a permission or SSO authorization (403)"},
	{NotFound, "not found (404), or the pull request, issue or stack does not exist"},
	{RateLimited, "the GitHub API rate limit was exceeded"},
	{Conflict, "conflict: a merge or rebase stopped"},
	{CIFailed, "CI failed"},
	{Unmet, "a condition was not met"},
	{Pending, "checks have not finished yet"},
	{Timeout, "timed out waiting; the state so far is on stdout, and the same command waits on"},
}

// Error is a failure as the user sees it. Kind is finer than Code, such as
// sso_required or missing_scope. Extra adds fields to the JSON error.
type Error struct {
	Code    ExitCode
	Kind    string
	Message string
	Hint    string
	Extra   map[string]any
}

func (e *Error) Error() string { return e.Message }

func UsageError(message, hint string) *Error {
	return &Error{Code: Usage, Kind: "usage", Message: message, Hint: hint}
}

var knownErrors = []struct {
	err  error
	code ExitCode
	kind string
}{
	{auth.ErrNoCredential, Unauthorized, "no_credential"},
	{repo.ErrNoGitHubRemote, Usage, "no_github_remote"},
	{repo.ErrInvalidRepo, Usage, "invalid_repo"},
	{repo.ErrUnsupportedHost, Usage, "unsupported_host"},
	{repo.ErrNotGitRepository, Usage, "not_git_repository"},
	{config.ErrInvalid, Usage, "invalid_config"},
	{ghclient.ErrDisallowedHost, Usage, "disallowed_host"},
	{ghclient.ErrPresetAuthorization, Usage, "authorization_header"},
}

func Classify(err error) *Error {
	if e, ok := errors.AsType[*Error](err); ok {
		return e
	}
	e := &Error{Code: Unexpected, Kind: "unexpected", Message: err.Error()}
	_, unfollowed := errors.AsType[*github.RedirectionError](err)
	if unfollowed || errors.Is(err, ghclient.ErrCrossHostRedirect) {
		e.Kind, e.Hint = "redirect_refused", "ghm sends the credential to no other host; for the log of a failed CI job, use `ghm ci logs`"
		return e
	}
	for _, k := range knownErrors {
		if errors.Is(err, k.err) {
			e.Code, e.Kind = k.code, k.kind
			return e
		}
	}
	if amb, ok := errors.AsType[*repo.AmbiguousError](err); ok {
		names := make([]string, len(amb.Candidates))
		for i, r := range amb.Candidates {
			names[i] = r.Owner + "/" + r.Repo
		}
		e.Code, e.Kind, e.Extra = Usage, "ambiguous_repo", map[string]any{"candidates": names}
		return e
	}
	if rl, ok := errors.AsType[*github.RateLimitError](err); ok {
		e.Code, e.Kind = RateLimited, "rate_limited"
		reset := rl.Rate.Reset.UTC().Format(time.RFC3339)
		e.Extra, e.Hint = map[string]any{"reset": reset}, "wait until "+reset+" and try again"
		return e
	}
	if abuse, ok := errors.AsType[*github.AbuseRateLimitError](err); ok {
		e.Code, e.Kind, e.Hint = RateLimited, "rate_limited", "wait a minute and try again"
		if abuse.RetryAfter != nil {
			e.Extra = map[string]any{"retry_after_seconds": int(abuse.RetryAfter.Seconds())}
			e.Hint = fmt.Sprintf("wait %s and try again", abuse.RetryAfter)
		}
		return e
	}
	if resp, ok := errors.AsType[*github.ErrorResponse](err); ok && resp.Response != nil {
		classifyResponse(e, resp.Response)
	}
	if gql, ok := errors.AsType[*ghclient.GraphQLError](err); ok {
		if known, ok := graphQLErrors[gql.Type()]; ok {
			e.Code, e.Kind, e.Hint = known.code, known.kind, known.hint
		}
	}
	return e
}

var graphQLErrors = map[string]struct {
	code       ExitCode
	kind, hint string
}{
	"NOT_FOUND":           {NotFound, "not_found", "check the number or name; a private repository also looks missing when the credential cannot read it"},
	"FORBIDDEN":           {Forbidden, "missing_scope", "the credential lacks a permission this request needs"},
	"INSUFFICIENT_SCOPES": {Forbidden, "missing_scope", "the credential lacks a permission this request needs"},
	"UNPROCESSABLE":       {Usage, "validation_failed", "GitHub rejected a value in the request; the message says which"},
	"RATE_LIMITED":        {RateLimited, "rate_limited", "wait a minute and try again"},
}

func classifyResponse(e *Error, resp *http.Response) {
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		e.Code, e.Kind = Unauthorized, "unauthorized"
		e.Hint = "GitHub rejected the credential from git; log in again, for example by running `git fetch`"
	case http.StatusForbidden:
		e.Code = Forbidden
		if sso := resp.Header.Get("X-GitHub-SSO"); sso != "" {
			e.Kind, e.Extra = "sso_required", ssoExtra(sso)
			e.Hint = "authorize the credential for the organization's SSO"
			if u, ok := e.Extra["url"]; ok {
				e.Hint += ": " + u.(string)
			}
			return
		}
		e.Kind, e.Hint = "missing_scope", "the credential lacks a permission this request needs"
		var details []string
		for _, h := range []struct{ key, header string }{
			{"accepted_permissions", "X-Accepted-GitHub-Permissions"},
			{"accepted_scopes", "X-Accepted-OAuth-Scopes"},
			{"token_scopes", "X-OAuth-Scopes"},
		} {
			if v := resp.Header.Get(h.header); v != "" {
				if e.Extra == nil {
					e.Extra = map[string]any{}
				}
				e.Extra[h.key] = v
				details = append(details, h.key+": "+v)
			}
		}
		if len(details) > 0 {
			e.Hint += " (" + strings.Join(details, "; ") + ")"
		}
	case http.StatusNotFound:
		e.Code, e.Kind = NotFound, "not_found"
		e.Hint = "check the name; a private repository also looks missing when the credential cannot read it"
	case http.StatusUnprocessableEntity:
		e.Code, e.Kind = Usage, "validation_failed"
		e.Hint = "GitHub rejected a value in the request; the message says which"
	}
}

// ssoExtra parses a header such as
// "required; url=https://github.com/orgs/ORG/sso?authorization_request=...".
func ssoExtra(header string) map[string]any {
	extra := map[string]any{}
	for part := range strings.SplitSeq(header, ";") {
		raw, ok := strings.CutPrefix(strings.TrimSpace(part), "url=")
		if !ok {
			continue
		}
		extra["url"] = raw
		if u, err := url.Parse(raw); err == nil {
			if org, ok := strings.CutPrefix(u.Path, "/orgs/"); ok {
				extra["org"], _, _ = strings.Cut(org, "/")
			}
		}
	}
	return extra
}

// quotedURL and bareURL match a URL, and in quotes also a path, whose query
// is everything after the first group.
var (
	quotedURL = regexp.MustCompile(`("(?:[A-Za-z][\w+.-]*:)?/[^"?]*)\?(?:[^"\\]|\\.)*`)
	bareURL   = regexp.MustCompile(`([A-Za-z][\w+.-]*://[^\s"?]*)\?(?:[^\s"]*[^\s":])?`)
)

func withoutQueries(s string) string {
	return bareURL.ReplaceAllString(quotedURL.ReplaceAllString(s, "$1"), "$1")
}

// Text is err's message without the query of any URL in it. GitHub redirects
// to URLs whose query alone gives access, and net/http puts them in errors.
// Print an error with PrintError or Text, never with its Error method.
func Text(err error) string { return withoutQueries(err.Error()) }

// PrintError writes e to w, as {"error":{...}} when asJSON is set.
func PrintError(w io.Writer, e *Error, asJSON bool) {
	message := withoutQueries(e.Message)
	if asJSON {
		members := []member{{"code", int(e.Code)}, {"kind", e.Kind}, {"message", message}, {"hint", e.Hint}}
		for _, k := range slices.Sorted(maps.Keys(e.Extra)) {
			if !slices.ContainsFunc(members, func(m member) bool { return m.key == k }) {
				members = append(members, member{k, e.Extra[k]})
			}
		}
		if b, err := appendObject([]byte(`{"error":`), members); err == nil {
			fmt.Fprintf(w, "%s}\n", b)
			return
		}
	}
	fmt.Fprintln(w, message)
	if e.Hint != "" {
		fmt.Fprintln(w, "hint:", e.Hint)
	}
}
