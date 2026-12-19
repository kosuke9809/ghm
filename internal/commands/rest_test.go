package commands_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

type restCall struct {
	Method, Path, Query string
	Header              http.Header
	Body                string
}

type route func(restCall) (status int, body string)

func reply(status int, body string) route {
	return func(restCall) (int, string) { return status, body }
}

type fakeREST struct {
	*httptest.Server
	mu    sync.Mutex
	calls []restCall
}

// restAPI serves routes, keyed by http.ServeMux pattern, records every
// request, and fails the test on a request no route takes.
func restAPI(t *testing.T, routes map[string]route) *fakeREST {
	t.Helper()
	f := &fakeREST{}
	mux := http.NewServeMux()
	for pattern, respond := range routes {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			call := restCall{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Clone(), string(body)}
			f.mu.Lock()
			f.calls = append(f.calls, call)
			f.mu.Unlock()
			status, out := respond(call)
			w.WriteHeader(status)
			fmt.Fprint(w, out)
		})
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	})
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}

func (f *fakeREST) Calls() []restCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// Writes are the requests other than GET and GraphQL, as "METHOD PATH" and,
// with a body, its JSON with sorted keys.
func (f *fakeREST) Writes() []string {
	var writes []string
	for _, c := range f.Calls() {
		if c.Method == http.MethodGet || c.Path == "/graphql" {
			continue
		}
		w := c.Method + " " + c.Path
		if c.Body != "" {
			var v any
			if err := json.Unmarshal([]byte(c.Body), &v); err != nil {
				w += " " + c.Body
			} else {
				b, _ := json.Marshal(v)
				w += " " + string(b)
			}
		}
		writes = append(writes, w)
	}
	return writes
}

// Find returns the first call to path with method.
func (f *fakeREST) Find(method, path string) (restCall, bool) {
	for _, c := range f.Calls() {
		if c.Method == method && c.Path == path {
			return c, true
		}
	}
	return restCall{}, false
}

func commitArgs(message string) []string {
	return []string{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", message}
}

func gitOut(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", args...).Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// auditLog reads the audit log of the test's state directory, failing the
// test if it holds the credential or an Authorization header.
func auditLog(t *testing.T) []map[string]any {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(os.Getenv("XDG_STATE_HOME"), "ghm", "*.jsonl"))
	var lines []map[string]any
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if s := string(data); strings.Contains(s, secret) || strings.Contains(s, "Bearer") || strings.Contains(strings.ToLower(s), "authorization") {
			t.Errorf("audit log leaks the credential or a header:\n%s", s)
		}
		for line := range strings.Lines(string(data)) {
			lines = append(lines, decode[map[string]any](t, line))
		}
	}
	return lines
}
