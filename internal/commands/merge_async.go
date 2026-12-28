package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/go-github/v93/github"

	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
)

const (
	// asyncMergeVersion is the API version of stacks and asynchronous merges.
	asyncMergeVersion = "2026-03-10"
	// asyncMergePoll is how often GitHub says to ask for the result.
	asyncMergePoll = time.Second
	// asyncMergeTimeout is how long to wait for the result. It is short of the
	// two minutes after which an agent's shell may kill the command, so that
	// the command can still say where the merge stands.
	asyncMergeTimeout = 90 * time.Second
)

// The states of an asynchronous merge. All but asyncPending are final, and
// asyncEnqueued leaves the rest to the merge queue.
const (
	asyncPending  = "pending"
	asyncMerged   = "merged"
	asyncEnqueued = "enqueued"
	asyncFailed   = "failed"
)

// mergeAsync merges t, and every open pull request below it in its stack, in
// one step that either merges all of them or none, and waits for GitHub to do
// it. It is the only way to merge a pull request of a stack. Body.SHA must be
// the head of t. It also vouches for the pull requests below, since GitHub
// refuses a stack in which one does not contain all of the one below it.
//
// When such a merge is running already, mergeAsync waits for that one, so a
// call that timed out can be repeated. With --dry-run the result is nil. On a
// timeout it is the pending one, next to the error.
func (a *app) mergeAsync(ctx context.Context, t prTarget, body github.PullRequestMergeAsyncRequest) (*github.PullRequestMergeAsyncResult, error) {
	path := fmt.Sprintf("repos/%s/pulls/%d/merge-async", t.base, t.number)
	result := &github.PullRequestMergeAsyncResult{}
	_, err := a.send(ctx, t.client, request{Method: http.MethodPut, Path: path, Body: body,
		Header: http.Header{"X-Github-Api-Version": {asyncMergeVersion}}}, result)
	if a.dryRun {
		return nil, err
	}
	if answer := asyncMergeAnswer(err); answer != nil {
		result = answer
		if isStatus(err, http.StatusConflict) && !sameMerge(body, answer.GetDetails()) {
			return nil, otherMergeRunning(t, answer.GetDetails())
		}
	} else if err != nil {
		return nil, err
	}

	if result.GetStatus() == asyncPending {
		uuid := result.GetDetails().GetUUID()
		api := ghclient.NewConditional(t.client, requestTimeout)
		api.APIVersion = asyncMergeVersion
		err := poll(ctx, a.cfg.Clock, asyncMergeTimeout, nil, func(ctx context.Context) (bool, time.Duration, error) {
			now := &github.PullRequestMergeAsyncResult{}
			if err := api.Get(ctx, path+"/"+uuid, now); err != nil {
				return false, asyncMergePoll, err
			}
			result = now
			return now.GetStatus() != asyncPending, asyncMergePoll, nil
		})
		if err != nil {
			if timedOut, ok := errors.AsType[*output.Error](err); ok && timedOut.Code == output.Timeout {
				timedOut.Message = fmt.Sprintf("GitHub is still merging pull request #%d after %s", t.number, asyncMergeTimeout)
			}
			return result, err
		}
	}

	switch result.GetStatus() {
	case asyncMerged, asyncEnqueued:
		return result, nil
	case asyncFailed:
		return nil, &output.Error{Code: output.Unmet, Kind: "merge_failed",
			Message: "nothing was merged: " + result.GetDetails().GetMessage()}
	}
	return nil, fmt.Errorf("GitHub answered the merge with an unknown status %q", result.GetStatus())
}

// asyncMergeAnswer is the merge result in a failed response, or nil when err
// holds none. GitHub sends one with 400 when the pull request cannot be merged
// as it is, and with 409 when a merge of it is running already.
func asyncMergeAnswer(err error) *github.PullRequestMergeAsyncResult {
	if !isStatus(err, http.StatusBadRequest) && !isStatus(err, http.StatusConflict) {
		return nil
	}
	resp, _ := errors.AsType[*github.ErrorResponse](err)
	var result github.PullRequestMergeAsyncResult
	if json.NewDecoder(resp.Response.Body).Decode(&result) != nil || result.GetStatus() == "" {
		return nil
	}
	return &result
}

// sameMerge reports whether the running merge does what body asks for.
func sameMerge(body github.PullRequestMergeAsyncRequest, running *github.PullRequestMergeAsyncDetails) bool {
	return running.GetExpectedHeadSHA() == body.GetSHA() &&
		(body.MergeMethod == nil || running.GetMergeMethod() == body.GetMergeMethod())
}

func otherMergeRunning(t prTarget, running *github.PullRequestMergeAsyncDetails) error {
	return &output.Error{Code: output.Unmet, Kind: "merge_in_progress",
		Message: fmt.Sprintf("another merge of pull request #%d is running, with method %s at %.7s",
			t.number, running.GetMergeMethod(), running.GetExpectedHeadSHA()),
		Hint: fmt.Sprintf("see how it ends with `ghm pr view %d -R %s`", t.number, t.base)}
}
