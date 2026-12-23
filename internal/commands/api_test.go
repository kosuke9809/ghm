package commands_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/kosuke9809/ghm/internal/auth/authtest"
	"github.com/kosuke9809/ghm/internal/output"
)

func apiWorld() map[string]route {
	return map[string]route{
		"GET /repos/{owner}/{repo}":               reply(200, `{"full_name":"o/r","private":false}`),
		"GET /repos/{owner}/{repo}/branches/{b}":  reply(200, `{"name":"feat"}`),
		"POST /repos/{owner}/{repo}/issues":       reply(201, `{"number":9,"html_url":"https://github.com/o/r/issues/9"}`),
		"GET /search/issues":                      reply(200, `{"total_count":0,"items":[]}`),
		"DELETE /repos/{owner}/{repo}/labels/{l}": reply(204, ``),
		"POST /graphql":                           reply(200, `{"data":{"viewer":{"login":"me"}}}`),
	}
}

func TestAPIGetNeedsNoYes(t *testing.T) {
	githubRepo(t)
	api := restAPI(t, apiWorld())

	got := run(t, opts{api: api.Server}, "api", "repos/{owner}/{repo}", "--jq", ".full_name")

	if got.code != output.OK || got.stdout != "o/r\n" {
		t.Errorf("got %d %q %q", got.code, got.stdout, got.stderr)
	}
	if calls := api.Calls(); len(calls) != 1 || calls[0].Method != "GET" || calls[0].Path != "/repos/o/r" {
		t.Errorf("calls = %+v", calls)
	}
	if log := auditLog(t); len(log) != 0 {
		t.Errorf("audit log = %v, want nothing for a GET", log)
	}
	assertNoSecret(t, got)
}

func TestAPIPrintsTheBodyAsItCameOrIndentedForATerminal(t *testing.T) {
	githubRepo(t)
	api := restAPI(t, apiWorld())

	raw := run(t, opts{api: api.Server}, "api", "repos/o/r")
	pretty := run(t, opts{api: api.Server, terminal: true}, "api", "repos/o/r")

	if raw.stdout != `{"full_name":"o/r","private":false}` {
		t.Errorf("raw = %q", raw.stdout)
	}
	if pretty.stdout != "{\n  \"full_name\": \"o/r\",\n  \"private\": false\n}\n" {
		t.Errorf("pretty = %q", pretty.stdout)
	}
}

func TestAPIAnythingButAPlainGetNeedsYes(t *testing.T) {
	for name, args := range map[string][]string{
		"method":      {"api", "-X", "DELETE", "repos/o/r/labels/x"},
		"method GET":  {"api", "--method", "GET", "repos/o/r"},
		"raw field":   {"api", "repos/o/r/issues", "-f", "title=x"},
		"typed field": {"api", "repos/o/r/issues", "-F", "title=x"},
		"input":       {"api", "repos/o/r/issues", "--input", "-"},
		"graphql":     {"api", "graphql", "-f", "query={viewer{login}}"},
	} {
		t.Run(name, func(t *testing.T) {
			githubRepo(t)
			api := restAPI(t, apiWorld())

			got := run(t, opts{api: api.Server, stdin: `{"title":"x"}`}, args...)

			if got.code != output.Usage || !strings.Contains(got.stderr, "cannot be undone") || !strings.Contains(got.stderr, "--yes") {
				t.Errorf("got %d %q", got.code, got.stderr)
			}
			if n := len(api.Calls()); n != 0 {
				t.Errorf("got %d calls, want none", n)
			}
		})
	}
}

func TestAPIPostWithYesIsSentAndLogged(t *testing.T) {
	githubRepo(t)
	api := restAPI(t, apiWorld())

	got := run(t, opts{api: api.Server}, "api", "repos/{owner}/{repo}/issues", "-f", "title=x", "-H", "X-Note: private", "--yes")

	if got.code != output.OK || got.stdout != `{"number":9,"html_url":"https://github.com/o/r/issues/9"}` {
		t.Fatalf("got %d %q %q", got.code, got.stdout, got.stderr)
	}
	if w := api.Writes(); !reflect.DeepEqual(w, []string{`POST /repos/o/r/issues {"title":"x"}`}) {
		t.Errorf("writes = %q", w)
	}
	if c, _ := api.Find("POST", "/repos/o/r/issues"); c.Header.Get("X-Note") != "private" {
		t.Errorf("header X-Note = %q", c.Header.Get("X-Note"))
	}
	log := auditLog(t)
	if len(log) != 1 {
		t.Fatalf("audit log has %d lines, want 1", len(log))
	}
	result, _ := log[0]["result"].(map[string]any)
	if log[0]["repo"] != "o/r" || log[0]["target"] != "POST repos/o/r/issues" || result["status"] != 201.0 || result["url"] != "https://github.com/o/r/issues/9" {
		t.Errorf("audit line = %v", log[0])
	}
	want := []any{"api", "repos/{owner}/{repo}/issues", "-f", "title=x", "-H", "[header]", "--yes"}
	if !reflect.DeepEqual(log[0]["command"], want) {
		t.Errorf("audit command = %v, want %v", log[0]["command"], want)
	}
}

func TestAPIAsksAtATerminal(t *testing.T) {
	githubRepo(t)
	api := restAPI(t, apiWorld())

	got := run(t, opts{api: api.Server, interactive: true, stdin: "y\n"}, "api", "-X", "DELETE", "repos/o/r/labels/x")

	if got.code != output.OK || got.stderr != "Send DELETE repos/o/r/labels/x.\nThis cannot be undone. Continue? [y/N] " || len(api.Writes()) != 1 {
		t.Errorf("got %d %q, writes %q", got.code, got.stderr, api.Writes())
	}
}

func TestAPISendsNothingWithoutAYes(t *testing.T) {
	githubRepo(t)
	api := restAPI(t, apiWorld())

	got := run(t, opts{api: api.Server, interactive: true, stdin: "n\n"}, "api", "-X", "DELETE", "repos/o/r/labels/x")

	if got.code != output.Usage || len(api.Calls()) != 0 {
		t.Errorf("got %d %q, calls %v", got.code, got.stderr, api.Calls())
	}
}

func TestAPITypedFieldsAndPlaceholders(t *testing.T) {
	githubRepo(t, []string{"checkout", "-q", "-b", "feat"})
	writeFile(t, "body.md", "from a file\n")
	api := restAPI(t, apiWorld())

	got := run(t, opts{api: api.Server}, "api", "--yes", "repos/{owner}/{repo}/issues",
		"-F", "n=5", "-F", "yes=true", "-F", "no=false", "-F", "none=null", "-F", "name={repo}", "-F", "on={branch}",
		"-F", "body=@body.md", "-f", "raw=5", "-f", "kept={owner}", "-F", "labels[]=a", "-F", "labels[]=b", "-F", "meta[k]=v")

	want := `POST /repos/o/r/issues {"body":"from a file\n","kept":"{owner}","labels":["a","b"],"meta":{"k":"v"},` +
		`"n":5,"name":"r","no":false,"none":null,"on":"feat","raw":"5","yes":true}`
	if w := api.Writes(); got.code != output.OK || !reflect.DeepEqual(w, []string{want}) {
		t.Errorf("got %d %q, writes %q, want %q", got.code, got.stderr, w, want)
	}
}

func TestAPIBranchPlaceholderInTheEndpoint(t *testing.T) {
	githubRepo(t, []string{"checkout", "-q", "-b", "feat"})
	api := restAPI(t, apiWorld())

	got := run(t, opts{api: api.Server}, "api", "repos/{owner}/{repo}/branches/{branch}")

	if _, ok := api.Find("GET", "/repos/o/r/branches/feat"); got.code != output.OK || !ok {
		t.Errorf("got %d %q, calls %+v", got.code, got.stderr, api.Calls())
	}
}

func TestAPIFieldsGoInTheQueryForGet(t *testing.T) {
	githubRepo(t)
	api := restAPI(t, apiWorld())

	got := run(t, opts{api: api.Server}, "api", "--yes", "-X", "GET", "search/issues", "-f", "q=is:open bug", "-F", "per_page=5")

	if c, ok := api.Find("GET", "/search/issues"); got.code != output.OK || !ok || c.Query != "per_page=5&q=is%3Aopen+bug" || c.Body != "" {
		t.Errorf("got %d %q, call %+v", got.code, got.stderr, c)
	}
}

func TestAPIInputIsTheBody(t *testing.T) {
	githubRepo(t)
	api := restAPI(t, apiWorld())

	got := run(t, opts{api: api.Server, stdin: `{"title":"from stdin"}`}, "api", "--yes", "repos/o/r/issues", "--input", "-", "-f", "note=q")

	c, _ := api.Find("POST", "/repos/o/r/issues")
	if got.code != output.OK || c.Body != `{"title":"from stdin"}` || c.Query != "note=q" || c.Header.Get("Content-Type") != "application/json" {
		t.Errorf("got %d %q, call %+v", got.code, got.stderr, c)
	}
}

func TestAPIGraphQLFieldsAreVariables(t *testing.T) {
	githubRepo(t)
	api := restAPI(t, apiWorld())

	got := run(t, opts{api: api.Server}, "api", "graphql", "-f", "query=query($n:Int!){viewer{login}}", "-F", "n=1", "--yes", "--jq", ".data.viewer.login")

	want := `POST /graphql {"query":"query($n:Int!){viewer{login}}","variables":{"n":1}}`
	c, _ := api.Find("POST", "/graphql")
	if got.code != output.OK || got.stdout != "me\n" || c.Method+" "+c.Path+" "+strings.TrimSpace(c.Body) != want {
		t.Errorf("got %d %q %q, call %+v", got.code, got.stdout, got.stderr, c)
	}
}

func TestAPIPaginateFollowsTheNextLink(t *testing.T) {
	githubRepo(t)
	var mu sync.Mutex
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		queries = append(queries, r.URL.RawQuery)
		mu.Unlock()
		if strings.Contains(r.URL.RawQuery, "page=2") {
			fmt.Fprint(w, `[{"number":2}]`)
			return
		}
		page2 := "http://" + r.Host + r.URL.Path + "?page=2&per_page=100"
		w.Header().Set("Link", `<`+page2+`>; rel="next", <`+page2+`>; rel="last"`)
		fmt.Fprint(w, `[{"number":1}]`)
	}))
	t.Cleanup(srv.Close)

	got := run(t, opts{api: srv}, "api", "repos/o/r/pulls", "--paginate", "--jq", ".[].number")

	mu.Lock()
	defer mu.Unlock()
	if got.code != output.OK || got.stdout != "1\n2\n" || !reflect.DeepEqual(queries, []string{"per_page=100", "page=2&per_page=100"}) {
		t.Errorf("got %d %q %q, queries %q", got.code, got.stdout, got.stderr, queries)
	}
}

func TestAPIRefusesBeforeSending(t *testing.T) {
	tests := []struct {
		name, want string
		args       []string
	}{
		{"another host", "not to example.com", []string{"api", "https://example.com/repos/o/r"}},
		{"Authorization header", "cannot set Authorization", []string{"api", "repos/o/r", "-H", "authorization: token x"}},
		{"bad header", `invalid --header "nocolon"`, []string{"api", "repos/o/r", "-H", "nocolon"}},
		{"field without a value", "needs a value", []string{"api", "--yes", "repos/o/r/issues", "-f", "title"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			api := restAPI(t, apiWorld())

			got := run(t, opts{api: api.Server}, tt.args...)

			if got.code != output.Usage || !strings.Contains(got.stderr, tt.want) {
				t.Errorf("got %d %q, want 2 with %q", got.code, got.stderr, tt.want)
			}
			if n := len(api.Calls()); n != 0 {
				t.Errorf("got %d calls, want none", n)
			}
		})
	}
}

func TestAPIAcceptsAFullURLOnTheAPIHost(t *testing.T) {
	githubRepo(t)
	api := restAPI(t, apiWorld())

	got := run(t, opts{api: api.Server}, "api", api.URL+"/repos/o/r", "--jq", ".full_name")

	if got.code != output.OK || got.stdout != "o/r\n" {
		t.Errorf("got %d %q %q", got.code, got.stdout, got.stderr)
	}
}

func TestAPIErrorStatusPrintsTheBodyAndExitsWithItsCode(t *testing.T) {
	githubRepo(t)
	world := apiWorld()
	world["GET /repos/{owner}/{repo}"] = reply(404, `{"message":"Not Found"}`)
	world["POST /repos/{owner}/{repo}/issues"] = reply(422, `{"message":"Validation Failed"}`)
	api := restAPI(t, world)

	missing := run(t, opts{api: api.Server}, "api", "repos/o/r")
	invalid := run(t, opts{api: api.Server}, "api", "--yes", "repos/o/r/issues", "-f", "title=")

	if missing.code != output.NotFound || missing.stdout != `{"message":"Not Found"}` {
		t.Errorf("404: got %d %q", missing.code, missing.stdout)
	}
	if invalid.code != output.Usage || invalid.stdout != `{"message":"Validation Failed"}` {
		t.Errorf("422: got %d %q", invalid.code, invalid.stdout)
	}
	log := auditLog(t)
	if len(log) != 1 {
		t.Fatalf("audit log = %v, want only the POST", log)
	}
	if result, _ := log[0]["result"].(map[string]any); result["status"] != 422.0 || log[0]["error"] != "validation_failed" {
		t.Errorf("audit line = %v", log[0])
	}
}

func TestAPIGraphQLErrorsExitWithTheirCode(t *testing.T) {
	githubRepo(t)
	world := apiWorld()
	world["POST /graphql"] = reply(200, gqlError("NOT_FOUND"))
	api := restAPI(t, world)

	got := run(t, opts{api: api.Server}, "api", "graphql", "-f", "query={repository(owner:\"o\",name:\"x\"){id}}", "--yes")

	if got.code != output.NotFound || got.stdout != gqlError("NOT_FOUND") || !strings.Contains(got.stderr, "GraphQL said NOT_FOUND") {
		t.Errorf("got %d %q %q", got.code, got.stdout, got.stderr)
	}
}

func TestAPIDryRunSendsNothing(t *testing.T) {
	githubRepo(t)
	api := restAPI(t, apiWorld())

	post := run(t, opts{api: api.Server}, "api", "-X", "POST", "repos/o/r/issues", "-f", "title=x", "--dry-run")
	get := run(t, opts{api: api.Server}, "api", "repos/o/r", "--dry-run")

	if post.code != output.OK || post.stdout != "POST /repos/o/r/issues\n{\n  \"title\": \"x\"\n}\n" {
		t.Errorf("POST: got %d %q %q", post.code, post.stdout, post.stderr)
	}
	if get.code != output.OK || get.stdout != "GET /repos/o/r\n" {
		t.Errorf("GET: got %d %q %q", get.code, get.stdout, get.stderr)
	}
	if n := len(api.Calls()); n != 0 {
		t.Errorf("got %d calls, want none", n)
	}
	if log := auditLog(t); len(log) != 0 {
		t.Errorf("audit log = %v, want nothing", log)
	}
}

func TestAPIWorksWithoutABaseRepositoryUntilAPlaceholderNeedsOne(t *testing.T) {
	gitRepo(t, authtest.Helper(secret))
	api := restAPI(t, apiWorld())

	plain := run(t, opts{api: api.Server}, "api", "repos/o/r", "--jq", ".full_name")
	placeholder := run(t, opts{api: api.Server}, "api", "repos/{owner}/{repo}")

	if plain.code != output.OK || plain.stdout != "o/r\n" {
		t.Errorf("plain: got %d %q %q", plain.code, plain.stdout, plain.stderr)
	}
	if placeholder.code != output.Usage {
		t.Errorf("placeholder: got %d %q", placeholder.code, placeholder.stderr)
	}
}
