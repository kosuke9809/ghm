package ghclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/google/go-github/v93/github"
)

// Conditional repeats GETs of the REST API. It keeps each URL's last answer
// with its ETag, so that GitHub answers 304, which does not count against the
// rate limit, while nothing has changed.
type Conditional struct {
	// APIVersion, when set, is sent as X-GitHub-Api-Version in place of the
	// client's.
	APIVersion string

	client  *github.Client
	timeout time.Duration
	answers map[string]answer
	now     time.Time
}

type answer struct {
	etag string
	body []byte
}

// NewConditional returns a Conditional that gives up on a request after
// timeout.
func NewConditional(c *github.Client, timeout time.Duration) *Conditional {
	return &Conditional{client: c, timeout: timeout, answers: map[string]answer{}}
}

// Now is the time on GitHub's clock when it last answered, or zero when that
// answer did not say.
func (c *Conditional) Now() time.Time { return c.now }

// Get decodes the JSON at path, relative to the API's base URL, into v. The
// error is a net.Error when no whole answer arrived.
func (c *Conditional) Get(ctx context.Context, path string, v any) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	req, err := c.client.NewRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	if c.APIVersion != "" {
		req.Header.Set("X-GitHub-Api-Version", c.APIVersion)
	}
	last := c.answers[path]
	if last.etag != "" {
		req.Header.Set("If-None-Match", last.etag)
	}
	var body bytes.Buffer
	resp, err := c.client.Do(req, &body)
	if resp != nil {
		c.now, _ = http.ParseTime(resp.Header.Get("Date"))
	}
	if failed, ok := errors.AsType[*github.ErrorResponse](err); ok && failed.Response.StatusCode == http.StatusNotModified {
		return json.Unmarshal(last.body, v)
	}
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusOK {
			return &url.Error{Op: "Get", URL: path, Err: err}
		}
		return err
	}
	c.answers[path] = answer{resp.Header.Get("ETag"), body.Bytes()}
	return json.Unmarshal(body.Bytes(), v)
}
