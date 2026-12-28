package commands_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kosuke9809/ghm/internal/commands"
	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
)

type opts struct {
	api         *httptest.Server
	stdin       string
	interactive bool
	terminal    bool
	errTerminal bool
	errSize     func() (width, height int, ok bool)
	browse      func(url string) error
	clock       commands.Clock
	logHost     http.RoundTripper
	ctx         context.Context
	listen      func(ctx context.Context, url string, timeout time.Duration, changed func())
}

type result struct {
	code           output.ExitCode
	stdout, stderr string
}

func run(t *testing.T, o opts, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cfg := commands.Config{Version: "test", Browse: o.browse, Clock: o.clock, LogHost: o.logHost, Listen: o.listen}
	if o.api != nil {
		cfg.ClientOptions = []ghclient.Option{ghclient.WithURLs(o.api.URL+"/", o.api.URL+"/")}
	}
	io := output.IO{In: strings.NewReader(o.stdin), Out: &stdout, Err: &stderr, Interactive: o.interactive, Terminal: o.terminal, ErrTerminal: o.errTerminal, ErrSize: o.errSize}
	ctx := o.ctx
	if ctx == nil {
		ctx = t.Context()
	}
	code := commands.Run(ctx, io, args, cfg)
	got := result{code, stdout.String(), stderr.String()}
	recordGolden(t, o, args, got)
	return got
}

func jsonError(t *testing.T, stderr string) map[string]any {
	t.Helper()
	var got struct{ Error map[string]any }
	if err := json.Unmarshal([]byte(stderr), &got); err != nil || got.Error == nil {
		t.Fatalf("stderr is not a JSON error: %v: %q", err, stderr)
	}
	return got.Error
}

func TestVersionShowsSchemaVersion(t *testing.T) {
	got := run(t, opts{}, "--version")

	if want := "ghm version test\nschema_version 1\n"; got.stdout != want || got.code != output.OK {
		t.Errorf("got %d %q, want 0 %q", got.code, got.stdout, want)
	}
}

func TestHelpExitCodesListsEveryCode(t *testing.T) {
	got := run(t, opts{}, "help", "exit-codes")

	for _, code := range []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 124} {
		if !regexp.MustCompile(fmt.Sprintf(`(?m)^\s+%d\s+\S`, code)).MatchString(got.stdout) {
			t.Errorf("exit code %d missing from:\n%s", code, got.stdout)
		}
	}
}

func TestRejectedCommandLineExitsWithUsage(t *testing.T) {
	got := run(t, opts{}, "--bogus")

	if got.code != output.Usage || !strings.Contains(got.stderr, "--bogus") {
		t.Errorf("got %d %q, want 2 naming the flag", got.code, got.stderr)
	}
}

func TestErrorsAreJSONWhenJSONIsAsked(t *testing.T) {
	got := run(t, opts{}, "bogus", "--json")

	e := jsonError(t, got.stderr)
	if got.code != output.Usage || e["code"] != 2.0 || e["kind"] != "usage" || e["message"] == "" {
		t.Errorf("got %d %v", got.code, e)
	}
}

func TestReadOnlyCommandsTakeNoDryRun(t *testing.T) {
	got := run(t, opts{}, "pr", "list", "--dry-run")

	if got.code != output.Usage || !strings.Contains(got.stderr, "--dry-run") {
		t.Errorf("got %d %q, want 2 naming the flag", got.code, got.stderr)
	}
}
