package ghclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/google/go-github/v93/github"
)

const (
	logTimeout = time.Minute
	maxLogSize = 32 << 20
)

var (
	// ErrLogTooLarge is the error for a log of more than 32 MiB.
	ErrLogTooLarge = errors.New("the log is larger than 32 MiB")
	// ErrNoLog is the error when GitHub redirected to a log that is not there,
	// as it does for a job that never started.
	ErrNoLog = errors.New("GitHub has no log for this job")
)

// JobLog downloads the log of a GitHub Actions job. c only asks where it is:
// GitHub redirects to a host outside the API, whose name changes, at a URL
// whose query gives access by itself. JobLog fetches that URL through
// logHost without the credential, over https only, and follows no further
// redirect. No error it returns holds the URL's query.
func JobLog(ctx context.Context, c *github.Client, logHost http.RoundTripper, owner, repo string, jobID int64) ([]byte, error) {
	target, resp, err := c.Actions.GetWorkflowJobLogs(ctx, owner, repo, jobID, 1)
	switch {
	case err != nil && resp == nil:
		return nil, err
	case err != nil && resp.StatusCode == http.StatusFound:
		return nil, errors.New("GitHub redirected to the job's log at a URL that cannot be parsed")
	case err != nil:
		// go-github reports any other status as plain text.
		if failed := github.CheckResponse(resp.Response); failed != nil {
			return nil, failed
		}
		return nil, err
	}
	if target.Scheme != "https" || target.Host == "" {
		return nil, fmt.Errorf("refusing to download the log from %s://%s, because it is not an https URL", target.Scheme, target.Host)
	}
	data, err := download(ctx, logHost, target)
	if err != nil {
		return nil, fmt.Errorf("download the log from %s: %w", target.Host, err)
	}
	return data, nil
}

func download(ctx context.Context, host http.RoundTripper, target *url.URL) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, withoutURL(err)
	}
	client := &http.Client{Transport: host, Timeout: logTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, withoutURL(err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, ErrNoLog
	default:
		return nil, fmt.Errorf("the host answered %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxLogSize+1))
	if err == nil && len(data) > maxLogSize {
		return nil, ErrLogTooLarge
	}
	return data, err
}

// withoutURL is the reason inside a *url.Error, without its URL.
func withoutURL(err error) error {
	if failed, ok := errors.AsType[*url.Error](err); ok {
		return failed.Err
	}
	return err
}
