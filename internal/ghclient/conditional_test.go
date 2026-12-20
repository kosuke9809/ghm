package ghclient_test

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/google/go-github/v93/github"

	"github.com/kosuke9809/ghm/internal/ghclient"
)

func conditional(t *testing.T, timeout time.Duration, handler http.HandlerFunc) *ghclient.Conditional {
	t.Helper()
	srv := newServer(t, handler)
	return ghclient.NewConditional(newClient(t, srv, srv), timeout)
}

func TestConditionalGetRepeatsTheLastAnswerOn304(t *testing.T) {
	version := 1
	var statuses []int
	c := conditional(t, time.Minute, func(w http.ResponseWriter, r *http.Request) {
		etag := fmt.Sprintf(`W/"%s-%d"`, r.URL.Query().Get("page"), version)
		status := http.StatusOK
		if r.Header.Get("If-None-Match") == etag {
			status = http.StatusNotModified
		}
		statuses = append(statuses, status)
		w.Header().Set("ETag", etag)
		w.WriteHeader(status)
		if status == http.StatusOK {
			fmt.Fprintf(w, `{"page":%q,"version":%d}`, r.URL.Query().Get("page"), version)
		}
	})
	type answer struct {
		Page    string
		Version int
	}
	get := func(path string, want answer) {
		t.Helper()
		var got answer
		if err := c.Get(t.Context(), path, &got); err != nil || got != want {
			t.Errorf("%s = %v, %v, want %v", path, got, err, want)
		}
	}

	get("x?page=1", answer{"1", 1})
	get("x?page=2", answer{"2", 1})
	get("x?page=1", answer{"1", 1})
	version = 2
	get("x?page=1", answer{"1", 2})
	get("x?page=1", answer{"1", 2})

	if got, want := fmt.Sprint(statuses), "[200 200 304 200 304]"; got != want {
		t.Errorf("statuses = %v, want %v", got, want)
	}
}

func TestConditionalGetKeepsTheLastAnswerAcrossAFailure(t *testing.T) {
	fail := false
	c := conditional(t, time.Minute, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case fail:
			w.WriteHeader(http.StatusBadGateway)
		case r.Header.Get("If-None-Match") == `"a"`:
			w.WriteHeader(http.StatusNotModified)
		default:
			w.Header().Set("ETag", `"a"`)
			fmt.Fprint(w, `1`)
		}
	})
	var n int
	if err := c.Get(t.Context(), "x", &n); err != nil {
		t.Fatal(err)
	}

	fail = true
	err := c.Get(t.Context(), "x", &n)
	if resp, ok := errors.AsType[*github.ErrorResponse](err); !ok || resp.Response.StatusCode != http.StatusBadGateway {
		t.Errorf("err = %v, want the 502", err)
	}
	fail, n = false, 0
	if err := c.Get(t.Context(), "x", &n); err != nil || n != 1 {
		t.Errorf("after the failure = %d, %v, want 1", n, err)
	}
}

func TestConditionalGetReportsNetworkFailures(t *testing.T) {
	tests := map[string]http.HandlerFunc{
		"no answer in time": func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
		"no answer at all":  func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
		"a body cut off": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "100")
			fmt.Fprint(w, `{"a":`)
		},
	}
	for name, handler := range tests {
		t.Run(name, func(t *testing.T) {
			c := conditional(t, 50*time.Millisecond, handler)

			var v any
			err := c.Get(t.Context(), "x", &v)

			if _, ok := errors.AsType[net.Error](err); !ok {
				t.Errorf("err = %v, want a net.Error", err)
			}
		})
	}
}

func TestConditionalNowIsTheTimeOfTheLastAnswer(t *testing.T) {
	first := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	answers := []struct {
		status int
		date   string
		want   time.Time
	}{
		{http.StatusOK, first.Format(http.TimeFormat), first},
		{http.StatusNotModified, first.Add(time.Minute).Format(http.TimeFormat), first.Add(time.Minute)},
		{http.StatusOK, "no date", time.Time{}},
	}
	i := 0
	c := conditional(t, time.Minute, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("ETag", `"1"`)
		w.Header().Set("Date", answers[i].date)
		w.WriteHeader(answers[i].status)
		if answers[i].status == http.StatusOK {
			fmt.Fprint(w, `{}`)
		}
	})
	for ; i < len(answers); i++ {
		var v struct{}
		if err := c.Get(t.Context(), "x", &v); err != nil || !c.Now().Equal(answers[i].want) {
			t.Errorf("answer %d: now %s, %v, want %s", i, c.Now(), err, answers[i].want)
		}
	}
}
