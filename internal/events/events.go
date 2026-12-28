// Package events hears from GitHub when a pull request changes. It listens
// through gh, because GitHub's Event Subscriptions API is in preview and
// refuses most other clients.
package events

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
)

// types are what every listener subscribes to. GitHub gives an account 100
// subscriptions, and makes one for each pull request and set of types, so one
// set keeps it to one for each pull request.
var types = []string{
	"com.github.pull_request.check_suite.status.changed.v1",
	"com.github.pull_request.comment.created.v1",
	"com.github.pull_request.head.changed.v1",
	"com.github.pull_request.merge_conflict.v1",
	"com.github.pull_request.review.submitted.v1",
	"com.github.pull_request.state.changed.v1",
}

// Listen calls changed each time something may have happened on the pull
// request at url, until ctx is done or timeout has passed. It returns early
// when gh cannot listen: it is not installed, older than 2.105, logged out, or
// GitHub refuses it.
//
// GitHub does not tell what happened while no one listened, so changed is also
// called whenever listening starts.
func Listen(ctx context.Context, url string, timeout time.Duration, changed func()) {
	// The timeout also ends a gh that outlives a killed ghm.
	cmd := exec.CommandContext(ctx, "gh", "event", "listen", "--resource", url, "--event", strings.Join(types, ","), "--follow", "--timeout", timeout.String())
	cmd.Env = append(os.Environ(), "GH_NO_UPDATE_NOTIFIER=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	cmd.Stderr = cmd.Stdout
	if cmd.Start() != nil {
		return
	}
	// Killing a gh that is a wrapper leaves what it started, which holds out open.
	defer context.AfterFunc(ctx, func() { out.Close() })()
	for lines := bufio.NewScanner(out); lines.Scan(); {
		if line := lines.Text(); strings.HasPrefix(line, "{") || strings.HasPrefix(line, "Listening for events") {
			changed()
		}
	}
	_ = cmd.Wait()
}
