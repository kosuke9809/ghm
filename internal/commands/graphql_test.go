package commands_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/kosuke9809/ghm/internal/auth/authtest"
)

type gqlCall struct {
	Query     string
	Variables map[string]any
}

type fakeGraphQL struct {
	*httptest.Server
	mu    sync.Mutex
	calls []gqlCall
}

// graphQL serves POST /graphql with the body respond returns for each
// request, and records the requests.
func graphQL(t *testing.T, respond func(gqlCall) string) *fakeGraphQL {
	t.Helper()
	f := &fakeGraphQL{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var call gqlCall
		if r.Method != http.MethodPost || r.URL.Path != "/graphql" || json.NewDecoder(r.Body).Decode(&call) != nil {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		f.mu.Lock()
		f.calls = append(f.calls, call)
		f.mu.Unlock()
		fmt.Fprint(w, respond(call))
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeGraphQL) Calls() []gqlCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func data(s string) string { return `{"data":` + s + `}` }

func gqlError(errType string) string {
	return `{"data":null,"errors":[{"type":"` + errType + `","message":"GraphQL said ` + errType + `"}]}`
}

// page answers a paginated query from nodes, honoring its first and after
// variables, with the index of the next node as the cursor.
func page(nodes []string, vars map[string]any) string {
	start := 0
	if after, ok := vars["after"].(string); ok {
		start, _ = strconv.Atoi(after)
	}
	end := min(start+int(vars["first"].(float64)), len(nodes))
	return fmt.Sprintf(`{"nodes":[%s],"pageInfo":{"hasNextPage":%t,"endCursor":"%d"}}`,
		strings.Join(nodes[start:end], ","), end < len(nodes), end)
}

// githubRepo makes a git repository whose only remote is github.com/o/r and
// whose credential helper returns the test secret.
func githubRepo(t *testing.T, cmds ...[]string) {
	t.Helper()
	gitRepo(t, authtest.Helper(secret), append([][]string{{"remote", "add", "origin", "https://github.com/o/r.git"}}, cmds...)...)
}

func decode[T any](t *testing.T, s string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatalf("%v: %q", err, s)
	}
	return v
}

func numbers(t *testing.T, stdout string) []int {
	t.Helper()
	var ns []int
	for _, row := range decode[[]struct{ Number int }](t, stdout) {
		ns = append(ns, row.Number)
	}
	return ns
}

func sequence(from, to int) []int {
	var ns []int
	for i := from; i <= to; i++ {
		ns = append(ns, i)
	}
	return ns
}
