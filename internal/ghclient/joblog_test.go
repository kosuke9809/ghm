package ghclient_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-github/v93/github"

	"github.com/kosuke9809/ghm/internal/ghclient"
)

const signed = "?se=2026&sig=c2lnbmF0dXJl"

// logHost is an https server on its own origin, as the log host is.
func logHost(t *testing.T, handler http.HandlerFunc) (*httptest.Server, func() []*http.Request) {
	t.Helper()
	rec := newServer(t, handler)
	s := httptest.NewTLSServer(rec.Config.Handler)
	t.Cleanup(s.Close)
	return s, rec.requests
}

func logAt(location string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", location)
		w.WriteHeader(http.StatusFound)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func assertNoSignature(t *testing.T, err error) {
	t.Helper()
	if s := err.Error(); strings.Contains(s, "sig=") || strings.Contains(s, "c2lnbmF0dXJl") {
		t.Errorf("the signature leaked: %s", s)
	}
}

func TestJobLogFetchesTheRedirectTargetWithoutTheCredential(t *testing.T) {
	host, requests := logHost(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "the log") })
	api := newServer(t, logAt(host.URL+"/job.txt"+signed))

	got, err := ghclient.JobLog(t.Context(), newClient(t, api, api), host.Client().Transport, "o", "r", 42)

	if err != nil || string(got) != "the log" {
		t.Fatalf("got %q, %v", got, err)
	}
	if reqs := api.requests(); len(reqs) != 1 || reqs[0].URL.Path != "/repos/o/r/actions/jobs/42/logs" || reqs[0].Header.Get("Authorization") == "" {
		t.Errorf("the API got %v", reqs)
	}
	reqs := requests()
	if len(reqs) != 1 || "?"+reqs[0].URL.RawQuery != signed {
		t.Fatalf("the log host got %v", reqs)
	}
	for name, values := range reqs[0].Header {
		if name == "Authorization" || name == "Cookie" || strings.Contains(strings.Join(values, " "), secret) {
			t.Errorf("the log host got %s: %s", name, values)
		}
	}
}

func TestJobLogRefusesWhatIsNotAnHTTPSURL(t *testing.T) {
	plain := newServer(t, nil)
	for name, location := range map[string]string{
		"http":        plain.URL + "/job.txt" + signed,
		"file":        "file:///etc/passwd" + signed,
		"relative":    "/job.txt" + signed,
		"no host":     "https:///job.txt" + signed,
		"unparsable":  "https://h.example/%zz" + signed,
		"no location": "",
	} {
		t.Run(name, func(t *testing.T) {
			api := newServer(t, logAt(location))

			_, err := ghclient.JobLog(t.Context(), newClient(t, api, api), http.DefaultTransport, "o", "r", 42)

			if err == nil {
				t.Fatal("JobLog succeeded")
			}
			assertNoSignature(t, err)
		})
	}
	if n := len(plain.requests()); n != 0 {
		t.Errorf("the http host got %d requests", n)
	}
}

func TestJobLogFailuresHideTheSignature(t *testing.T) {
	other, otherRequests := logHost(t, nil)
	for name, handler := range map[string]http.HandlerFunc{
		"another redirect": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other.URL+"/x"+signed, http.StatusFound)
		},
		"redirect that cannot be read": logAt("https://h.example/%zz" + signed),
		"expired signature":            func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) },
		"dropped connection":           func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
	} {
		t.Run(name, func(t *testing.T) {
			host, _ := logHost(t, handler)
			api := newServer(t, logAt(host.URL+"/job.txt"+signed))

			_, err := ghclient.JobLog(t.Context(), newClient(t, api, api), host.Client().Transport, "o", "r", 42)

			if err == nil || !strings.Contains(err.Error(), strings.TrimPrefix(host.URL, "https://")) {
				t.Fatalf("err = %v, want one that names the log host", err)
			}
			if name != "redirect that cannot be read" {
				assertNoSignature(t, err)
			}
		})
	}
	if n := len(otherRequests()); n != 0 {
		t.Errorf("the second redirect was followed %d times", n)
	}
}

func TestJobLogTellsWhenTheLogHostHasNoLog(t *testing.T) {
	host, _ := logHost(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
	api := newServer(t, logAt(host.URL+"/job.txt"+signed))

	_, err := ghclient.JobLog(t.Context(), newClient(t, api, api), host.Client().Transport, "o", "r", 42)

	if !errors.Is(err, ghclient.ErrNoLog) {
		t.Errorf("err = %v, want ErrNoLog", err)
	}
}

func TestJobLogBoundsTimeAndSize(t *testing.T) {
	api := newServer(t, logAt("https://h.example/job.txt"+signed))
	var read int64
	endless := roundTrip(func(r *http.Request) (*http.Response, error) {
		if _, ok := r.Context().Deadline(); !ok {
			t.Error("the download has no deadline")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(readerFunc(func(p []byte) (int, error) {
			read += int64(len(p))
			return len(p), nil
		}))}, nil
	})

	_, err := ghclient.JobLog(t.Context(), newClient(t, api, api), endless, "o", "r", 42)

	if !errors.Is(err, ghclient.ErrLogTooLarge) || read > 64<<20 {
		t.Errorf("read %d bytes, err = %v", read, err)
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

func TestJobLogKeepsTheStatusGitHubAnswered(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusGone} {
		api := newServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })

		_, err := ghclient.JobLog(t.Context(), newClient(t, api, api), http.DefaultTransport, "o", "r", 42)

		if failed, ok := errors.AsType[*github.ErrorResponse](err); !ok || failed.Response.StatusCode != status {
			t.Errorf("err = %v, want the %d response", err, status)
		}
	}
}
