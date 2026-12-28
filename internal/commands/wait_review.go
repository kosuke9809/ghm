package commands

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/config"
	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

// fromRequested is the --from value that stands for everyone whose review is
// requested.
const fromRequested = "requested"

// copilotLogins are the names Copilot's reviewer goes by: in review requests,
// in GraphQL, and as the author of a review. GET /users knows only the last as
// Copilot, and the second is an organization there.
var copilotLogins = []string{"Copilot", "copilot-pull-request-reviewer", "copilot-pull-request-reviewer[bot]"}

const copilotID = 175728472

type reviewState string

const (
	reviewWaiting          reviewState = "waiting"
	reviewChangesRequested reviewState = "changes_requested"
	// reviewWithdrawn is a reviewer whose request was taken back, or a wait
	// left with no one else.
	reviewWithdrawn reviewState = "withdrawn"
	// reviewDone is a wait whose reviewers have all reviewed or withdrawn. A
	// reviewer has the state of their review instead.
	reviewDone reviewState = "reviewed"
)

// awaitedReviewer is who a wait is for, and what they did since it began.
type awaitedReviewer struct {
	// name is a login, or the alias of a bot that may have several ids.
	name      string
	ids       []int64
	review    *github.PullRequestReview
	withdrawn bool
}

func (r awaitedReviewer) is(u *github.User) bool { return slices.Contains(r.ids, u.GetID()) }

// losesRequest reports whether e takes back the request for r's review.
func (r awaitedReviewer) losesRequest(e *github.IssueEvent) bool {
	return e.GetEvent() == "review_request_removed" && r.is(e.GetRequestedReviewer())
}

func (r awaitedReviewer) state() reviewState {
	switch {
	case r.review != nil:
		return reviewState(strings.ToLower(r.review.GetState()))
	case r.withdrawn:
		return reviewWithdrawn
	}
	return reviewWaiting
}

// history is the reviews of a pull request and the events on it, oldest first.
type history struct {
	reviews []*github.PullRequestReview
	events  []*github.IssueEvent
}

func submittedAt(v *github.PullRequestReview) time.Time { return v.GetSubmittedAt().Time }
func createdAt(e *github.IssueEvent) time.Time          { return e.GetCreatedAt().Time }

// asked reports whether a request for u's review was open at since or has been
// made after it. A request stays open until it is withdrawn or u submits a
// review, be it only a reply to a thread.
func (h history) asked(u *github.User, since time.Time) bool {
	asked := false
	for _, e := range h.events {
		if e.GetRequestedReviewer().GetID() != u.GetID() {
			continue
		}
		asks := e.GetEvent() == "review_requested"
		if createdAt(e).Before(since) {
			asked = asks && !slices.ContainsFunc(h.reviews, func(v *github.PullRequestReview) bool {
				return v.GetUser().GetID() == u.GetID() && submittedAt(v).After(createdAt(e)) && submittedAt(v).Before(since)
			})
		} else {
			asked = asked || asks
		}
	}
	return asked
}

// until is h with only the reviews submitted up to t.
func (h history) until(t time.Time) history {
	h.reviews = slices.DeleteFunc(slices.Clone(h.reviews), func(v *github.PullRequestReview) bool { return submittedAt(v).After(t) })
	return h
}

// update takes in what happened since the wait began.
// Only an event shows a withdrawal: GitHub also stops listing as requested
// whoever submits a review, even one that only replies to a thread.
func (r *awaitedReviewer) update(since history) {
	if r.withdrawn {
		return
	}
	r.review = nil
	for _, v := range since.reviews {
		if !r.is(v.GetUser()) || (v.GetState() == "COMMENTED" && strings.TrimSpace(v.GetBody()) == "") {
			continue
		}
		// As on GitHub, a comment does not replace an approval or a request
		// for changes.
		if decides := v.GetState() == "APPROVED" || v.GetState() == "CHANGES_REQUESTED"; decides || r.review == nil {
			r.review = v
		}
	}
	r.withdrawn = slices.ContainsFunc(since.events, r.losesRequest)
}

// reviewerList prints for a person as each reviewer's name and state.
type reviewerList []awaitedReviewer

func (l reviewerList) String() string {
	s := make([]string, len(l))
	for i, r := range l {
		s[i] = fmt.Sprintf("%s %s", r.name, r.state())
	}
	return strings.Join(s, ", ")
}

func (l reviewerList) MarshalJSON() ([]byte, error) {
	type row struct {
		Reviewer    string            `json:"reviewer"`
		State       reviewState       `json:"state"`
		URL         *string           `json:"url"`
		SubmittedAt *github.Timestamp `json:"submitted_at"`
	}
	rows := make([]row, len(l))
	for i, r := range l {
		rows[i] = row{Reviewer: r.name, State: r.state()}
		if r.review != nil {
			rows[i].URL, rows[i].SubmittedAt = r.review.HTMLURL, r.review.SubmittedAt
		}
	}
	return json.Marshal(rows)
}

// in returns the names of the reviewers in state.
func (l reviewerList) in(state reviewState) []string {
	var names []string
	for _, r := range l {
		if r.state() == state {
			names = append(names, r.name)
		}
	}
	return names
}

func (l reviewerList) state() reviewState {
	switch {
	case len(l.in(reviewChangesRequested)) > 0:
		return reviewChangesRequested
	case len(l) == 0 || len(l.in(reviewWaiting)) > 0:
		return reviewWaiting
	case len(l.in(reviewWithdrawn)) == len(l):
		return reviewWithdrawn
	}
	return reviewDone
}

type waitReviewResult struct {
	number       int
	reviewers    reviewerList
	skippedTeams []string
	elapsed      time.Duration
	since        string
}

var waitReviewFields = tableOf([]output.Field[waitReviewResult]{
	{Name: "number", Get: func(r waitReviewResult) any { return r.number }},
	{Name: "state", Get: func(r waitReviewResult) any { return r.reviewers.state() }},
	{Name: "reviewers", Get: func(r waitReviewResult) any { return r.reviewers }},
	{Name: "skipped_teams", Get: func(r waitReviewResult) any { return r.skippedTeams }},
	{Name: "elapsed_seconds", Get: func(r waitReviewResult) any { return int(r.elapsed.Seconds()) }},
	{Name: "since", Get: func(r waitReviewResult) any { return optional(r.since) }},
}, "state", "reviewers")

func newWaitReview(a *app) *cobra.Command {
	var timeout time.Duration
	var from string
	var since time.Time
	cmd := &cobra.Command{
		Use:   "review [<number> | <url> | <branch>] --from <who> --timeout <duration>",
		Short: "Wait for someone to review a pull request",
		Long: "Wait until --from has reviewed a pull request, and say how. Without an argument, use the pull request whose " +
			"head is the current branch.\n\n" +
			"--from is a login, copilot, an alias from review_bots in the config, or requested: everyone whose review is " +
			"requested when the wait begins. Someone whose request is withdrawn is no longer waited for, and someone asked " +
			"later is not either. Teams are skipped with a warning.\n\n" +
			"Only a review submitted after the wait began counts. With --since, one submitted at that time or later does, " +
			"and requested also covers whoever was asked then and has reviewed by now. A review that only comments, with no " +
			"text of its own, does not count, because a reply to a thread looks the same.\n\n" +
			"Exits 0 when everyone waited for has approved or commented; 9 as soon as one requested changes; 2 when there " +
			"is no one to wait for; and 124 at --timeout. Then run it again with --since from the hint (JSON field " +
			"since), so that a review in between counts.",
		Example: "  ghm wait review --from copilot --timeout 9m\n" +
			"  ghm wait review --from copilot --timeout 9m --since 2026-01-02T15:04:05Z\n" +
			"  ghm wait review 123 --from octocat --timeout 9m\n" +
			"  ghm wait review --from requested --timeout 9m --json state,reviewers\n" +
			"  ghm wait review --from requested --timeout 9m --json reviewers --jq '.reviewers[] | select(.state == \"waiting\") | .reviewer'",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	out := output.BindObject(cmd, waitReviewFields)
	cmd.Flags().DurationVar(&timeout, "timeout", 0, "Give up after this `duration`, such as 90s or 9m (required)")
	cmd.Flags().StringVar(&from, "from", "", "Wait for a review from `who`: a login, copilot, a review_bots alias, or requested (required)")
	cmd.Flags().TimeVar(&since, "since", time.Time{}, []string{time.RFC3339}, "Count the reviews submitted at this `time` or later, such as 2026-01-02T15:04:05Z")
	_ = cmd.MarkFlagRequired("timeout")
	_ = cmd.MarkFlagRequired("from")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if from == "" {
			return output.UsageError("--from is empty", "use a login, copilot, a review_bots alias, or requested")
		}
		root, _ := repo.Root(cmd.Context())
		cfg, err := config.Load(root)
		if err != nil {
			return err
		}
		// GitHub tells the time of a review to the second.
		since = since.Truncate(time.Second)
		w := &reviewWait{app: a, arg: optionalArg(args), from: from, since: since, bots: cfg.ReviewBots, started: a.cfg.Clock.Now(),
			reviews:      additions[*github.PullRequestReview]{since: since, at: submittedAt},
			events:       additions[*github.IssueEvent]{since: since, at: createdAt},
			skippedTeams: []string{}}
		err = runWait(cmd.Context(), a, out, timeout, w, a.onScreen(w.view, a.changesOf(&w.target)))
		if e, ok := errors.AsType[*output.Error](err); ok && e.Code == output.Timeout && w.resume() != "" {
			e.Hint = fmt.Sprintf("run the same command again with --since %s to keep waiting", w.resume())
		}
		return err
	}
	return cmd
}

// additions is a list on GitHub that only grows, less what it held before
// since, or without since, on the first look. Telling that apart by id keeps
// this machine's clock out of it.
type additions[T interface{ GetID() int64 }] struct {
	since time.Time
	at    func(T) time.Time
	old   map[int64]bool
}

func (a *additions[T]) in(items []T) []T {
	if a.old == nil {
		a.old = map[int64]bool{}
		for _, item := range items {
			a.old[item.GetID()] = a.since.IsZero() || a.at(item).Before(a.since)
		}
	}
	return slices.DeleteFunc(slices.Clone(items), func(item T) bool { return a.old[item.GetID()] })
}

// reviewWait is one run of wait review.
type reviewWait struct {
	*app
	arg, from string
	since     time.Time
	bots      map[string][]string
	started   time.Time

	// began is started on GitHub's clock, or zero until GitHub has answered.
	began        time.Time
	target       prTarget
	api          *ghclient.Conditional
	reviews      additions[*github.PullRequestReview]
	events       additions[*github.IssueEvent]
	reviewers    reviewerList
	skippedTeams []string
	shown        string
}

func (w *reviewWait) look(ctx context.Context) (done bool, again time.Duration, err error) {
	if w.target.client == nil {
		t, err := w.resolvePR(ctx, w.arg)
		if err != nil {
			return false, 0, err
		}
		w.target, w.api = t, ghclient.NewConditional(t.client, requestTimeout)
	}
	// The first look reads these before it settles who to wait for, so that
	// nothing they do after that is taken for old.
	var all, since history
	all.reviews, err = w.submittedReviews(ctx)
	now := w.api.Now()
	if w.began.IsZero() && !now.IsZero() {
		w.began = now.Add(w.started.Sub(w.cfg.Clock.Now())).Truncate(time.Second)
	}
	if err != nil {
		return false, 0, err
	}
	since.reviews = w.reviews.in(all.reviews)
	if w.from == fromRequested {
		if all.events, err = w.allEvents(ctx); err != nil {
			return false, 0, err
		}
		since.events = w.events.in(all.events)
	}
	if w.reviewers == nil {
		if !now.IsZero() && w.since.After(now) {
			return false, 0, futureSince(w.since, now)
		}
		if w.reviewers, err = w.awaited(ctx, all, since); err != nil {
			return false, 0, err
		}
	}
	for i := range w.reviewers {
		w.reviewers[i].update(since)
	}
	w.progress()
	return w.reviewers.state() != reviewWaiting, 0, nil
}

// futureSince is the error for a since past now, the time on GitHub's clock.
func futureSince(since, now time.Time) error {
	return output.UsageError(fmt.Sprintf("--since %s is in the future", since.Format(time.RFC3339)),
		"use a time up to "+now.Format(time.RFC3339)+", which it is now on GitHub's clock")
}

// resume is the --since with which another run continues this one, or empty
// when GitHub has not answered.
func (w *reviewWait) resume() string {
	if t := cmp.Or(w.since, w.began); !t.IsZero() {
		return t.Format(time.RFC3339)
	}
	return ""
}

func (w *reviewWait) submittedReviews(ctx context.Context) ([]*github.PullRequestReview, error) {
	all, err := getPages(ctx, w.api, fmt.Sprintf("repos/%s/pulls/%d/reviews", w.target.base, w.target.number), nil,
		func(p []*github.PullRequestReview) []*github.PullRequestReview { return p })
	// The viewer's own draft has the id it keeps once submitted.
	return slices.DeleteFunc(all, func(r *github.PullRequestReview) bool { return r.GetState() == "PENDING" }), err
}

func (w *reviewWait) allEvents(ctx context.Context) ([]*github.IssueEvent, error) {
	return getPages(ctx, w.api, fmt.Sprintf("repos/%s/issues/%d/events", w.target.base, w.target.number), nil,
		func(p []*github.IssueEvent) []*github.IssueEvent { return p })
}

// awaited is who --from stands for, given all that happened on the pull request
// and what happened since the wait began.
func (w *reviewWait) awaited(ctx context.Context, all, since history) (reviewerList, error) {
	if w.from == fromRequested {
		return w.requested(ctx, all, since)
	}
	logins := w.bots[w.from]
	if strings.EqualFold(w.from, "copilot") {
		logins = slices.Concat([]string{"Copilot"}, w.bots["copilot"])
	}
	if len(logins) == 0 {
		logins = []string{w.from}
	}
	r := awaitedReviewer{name: w.from}
	var unknown []string
	for _, login := range logins {
		id, err := w.reviewerID(ctx, login)
		if err != nil {
			return nil, err
		}
		if id == 0 {
			unknown = append(unknown, login)
			continue
		}
		r.ids = append(r.ids, id)
	}
	if len(r.ids) == 0 {
		return nil, &output.Error{Code: output.NotFound, Kind: "not_found",
			Message: fmt.Sprintf("GitHub has no user or bot named %s", strings.Join(unknown, " or ")),
			Hint:    "use a login, such as octocat or dependabot[bot], copilot, an alias from review_bots in the config, or requested"}
	}
	for _, login := range unknown {
		fmt.Fprintf(w.io.Err, "warning: GitHub has no user or bot named %s, which review_bots lists for %s\n", login, w.from)
	}
	return reviewerList{r}, nil
}

// reviewerID is login's id, or 0 when no one who can review has that login.
func (w *reviewWait) reviewerID(ctx context.Context, login string) (int64, error) {
	if slices.ContainsFunc(copilotLogins, func(l string) bool { return strings.EqualFold(l, login) }) {
		return copilotID, nil
	}
	var u github.User
	err := w.api.Get(ctx, "users/"+url.PathEscape(login), &u)
	if isStatus(err, http.StatusNotFound) || u.GetType() == "Organization" {
		return 0, nil
	}
	return u.GetID(), err
}

func (w *reviewWait) requested(ctx context.Context, all, since history) (reviewerList, error) {
	var pr github.PullRequest
	if err := w.api.Get(ctx, fmt.Sprintf("repos/%s/pulls/%d", w.target.base, w.target.number), &pr); err != nil {
		return nil, err
	}
	var l reviewerList
	for _, u := range pr.RequestedReviewers {
		l = append(l, awaitedReviewer{name: u.GetLogin(), ids: []int64{u.GetID()}})
	}
	if !w.since.IsZero() {
		l = w.catchUp(l, all, since)
	}
	for _, t := range pr.RequestedTeams {
		w.skippedTeams = append(w.skippedTeams, w.target.base.Owner+"/"+t.GetSlug())
	}
	teams := strings.Join(w.skippedTeams, ", ")
	switch {
	case len(l) == 0 && teams != "":
		return nil, noReviewers(fmt.Sprintf("only teams are asked to review pull request #%d (%s), and which member's review to wait for is unknown", w.target.number, teams))
	case len(l) == 0:
		return nil, noReviewers(fmt.Sprintf("no one is asked to review pull request #%d", w.target.number))
	case teams != "":
		fmt.Fprintf(w.io.Err, "warning: not waiting for %s, because which member's review to wait for is unknown\n", teams)
	}
	return l, nil
}

// catchUp makes l, who is asked for a review now, what a wait that began at
// --since would have by now.
func (w *reviewWait) catchUp(l reviewerList, all, since history) reviewerList {
	for _, e := range all.events {
		u := e.GetRequestedReviewer()
		if u != nil && !slices.ContainsFunc(l, func(r awaitedReviewer) bool { return r.is(u) }) && all.asked(u, w.since) {
			l = append(l, awaitedReviewer{name: u.GetLogin(), ids: []int64{u.GetID()}})
		}
	}
	for i, r := range l {
		// What they say after a withdrawal no longer counts.
		if j := slices.IndexFunc(since.events, r.losesRequest); j >= 0 {
			l[i].update(since.until(createdAt(since.events[j])))
		}
	}
	return l
}

func noReviewers(message string) *output.Error {
	return &output.Error{Code: output.Usage, Kind: "no_reviewers", Message: message, Hint: "pass --from <login> to wait for one person"}
}

// progress tells a person at a terminal without a waitScreen that a reviewer's
// state changed.
func (w *reviewWait) progress() {
	now := w.reviewers.String()
	if !w.io.ErrTerminal || w.io.ErrSize != nil || now == w.shown {
		return
	}
	w.shown = now
	fmt.Fprintln(w.io.Err, now)
}

func (w *reviewWait) view() waitView {
	if w.reviewers == nil {
		return waitView{title: "Waiting for GitHub to answer"}
	}
	v := waitView{title: fmt.Sprintf("Waiting for a review of #%d", w.target.number)}
	for _, r := range w.reviewers {
		v.rows = append(v.rows, waitRow{fmt.Sprintf("%-17s", r.state()), "  " + r.name})
	}
	return v
}

func (w *reviewWait) result() waitReviewResult {
	return waitReviewResult{number: w.target.number, reviewers: w.reviewers, skippedTeams: w.skippedTeams, elapsed: w.cfg.Clock.Now().Sub(w.started),
		since: w.resume()}
}

func (w *reviewWait) outcome() error {
	switch w.reviewers.state() {
	case reviewChangesRequested:
		return &output.Error{Code: output.Unmet, Kind: "changes_requested",
			Message: fmt.Sprintf("%s requested changes on pull request #%d", strings.Join(w.reviewers.in(reviewChangesRequested), ", "), w.target.number),
			Hint:    fmt.Sprintf("see what they ask for with `ghm review comments %d` and at the review's url", w.target.number)}
	case reviewWithdrawn:
		return noReviewers(fmt.Sprintf("every request to review pull request #%d was withdrawn", w.target.number))
	}
	return nil
}
