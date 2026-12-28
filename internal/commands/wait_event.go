package commands

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/output"
)

type eventKind string

const (
	eventComment  eventKind = "comment"
	eventReview   eventKind = "review"
	eventState    eventKind = "state"
	eventPush     eventKind = "push"
	eventCI       eventKind = "ci"
	eventConflict eventKind = "conflict"
)

var eventKinds = []eventKind{eventComment, eventReview, eventState, eventPush, eventCI, eventConflict}

// stateEvents are the events of a pull request's timeline that change its state,
// and the state each leaves it in.
var stateEvents = map[string]string{
	"merged":             "merged",
	"closed":             "closed",
	"reopened":           "reopened",
	"ready_for_review":   "ready_for_review",
	"convert_to_draft":   "draft",
	"converted_to_draft": "draft",
}

// prEvent is something that happened on a pull request, and what it says. Of a
// push, CI or a conflict, GitHub does not say who caused it.
type prEvent struct {
	Kind eventKind `json:"kind"`
	// State is what a review decided, or what the pull request or its CI came to.
	State    *string       `json:"state"`
	Author   *string       `json:"author"`
	At       *time.Time    `json:"at"`
	Body     *string       `json:"body"`
	URL      string        `json:"url"`
	Comments []lineComment `json:"comments"`
}

// lineComment is a comment of a review on a line of the diff.
type lineComment struct {
	Path string `json:"path"`
	// Line is null once the line is no longer in the diff.
	Line *int   `json:"line"`
	Body string `json:"body"`
	URL  string `json:"url"`
}

// eventList prints for a person as a line for each event.
type eventList []prEvent

func (l eventList) MarshalJSON() ([]byte, error) {
	events := append([]prEvent{}, l...)
	for i := range events {
		if events[i].Comments == nil {
			events[i].Comments = []lineComment{}
		}
	}
	return json.Marshal(events)
}

func (l eventList) String() string {
	lines := make([]string, len(l))
	for i, e := range l {
		s := string(e.Kind)
		if e.State != nil {
			s += " " + *e.State
		}
		if e.Author != nil {
			s += " by " + *e.Author
		}
		if n := len(e.Comments); n > 0 {
			s += fmt.Sprintf(" with %d on lines", n)
		}
		lines[i] = s + " " + e.URL
	}
	return strings.Join(lines, ", ")
}

type waitEventResult struct {
	number  int
	events  eventList
	head    string
	checks  checkList
	elapsed time.Duration
	since   string
}

var waitEventFields = tableOf([]output.Field[waitEventResult]{
	{Name: "number", Get: func(r waitEventResult) any { return r.number }},
	{Name: "events", Get: func(r waitEventResult) any { return r.events }},
	{Name: "head_sha", Get: func(r waitEventResult) any { return r.head }},
	{Name: "checks", Get: func(r waitEventResult) any { return r.checks }},
	{Name: "elapsed_seconds", Get: func(r waitEventResult) any { return int(r.elapsed.Seconds()) }},
	{Name: "since", Get: func(r waitEventResult) any { return optional(r.since) }},
}, "events", "checks", "since")

func newWaitEvent(a *app) *cobra.Command {
	var timeout time.Duration
	var since time.Time
	var only []string
	cmd := &cobra.Command{
		Use:   "event [<number> | <url> | <branch>] --timeout <duration>",
		Short: "Wait for anything to happen on a pull request",
		Long: "Wait until something happens on a pull request, and print it with what it says, such as the text of a comment " +
			"or the line comments of a review. Without an argument, use the pull request whose head is the current branch.\n\n" +
			"The kinds of event are comment, review, state (merged, closed, reopened, ready_for_review or draft), push, ci " +
			"(passed or failed) and conflict. ci is judged as wait ci does.\n\n" +
			"What happened before the wait began does not count, whoever did it. To miss nothing between two waits, pass the " +
			"since of the last one as --since: comments, reviews, states and CI from that time on count then, your own " +
			"included. A push or a conflict only counts while waiting; compare head_sha.\n\n" +
			"Exits 0 when something happened, and 124 at --timeout.",
		Example: "  ghm wait event --timeout 9m --json\n" +
			"  ghm wait event 123 --timeout 9m --only comment,review --json events,since\n" +
			"  ghm wait event --timeout 9m --since 2026-01-02T15:04:05Z\n" +
			"  ghm wait event --timeout 9m --json events --jq '.events[] | .body'",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	out := output.BindObject(cmd, waitEventFields)
	cmd.Flags().DurationVar(&timeout, "timeout", 0, "Give up after this `duration`, such as 90s or 9m (required)")
	cmd.Flags().StringSliceVar(&only, "only", nil, "Wait for these `kinds` of event alone, comma-separated")
	cmd.Flags().TimeVar(&since, "since", time.Time{}, []string{time.RFC3339}, "Count what happened at this `time` or later, such as 2026-01-02T15:04:05Z")
	_ = cmd.MarkFlagRequired("timeout")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		w := &eventWait{headWatch: a.watchHead(optionalArg(args), checkGrace), since: since.Truncate(time.Second)}
		for _, kind := range only {
			if !slices.Contains(eventKinds, eventKind(kind)) {
				return output.UsageError(fmt.Sprintf("invalid --only %q", kind), "use one or more of "+joined(eventKinds))
			}
			w.only = append(w.only, eventKind(kind))
		}
		err := runWait(cmd.Context(), a, out, timeout, w, a.onScreen(w.view, a.changesOf(&w.target)))
		if e, ok := errors.AsType[*output.Error](err); ok && e.Code == output.Timeout && w.resume() != "" {
			e.Hint = fmt.Sprintf("run the same command again with --since %s to keep waiting", w.resume())
		}
		return err
	}
	return cmd
}

func joined[T ~string](items []T) string {
	s := make([]string, len(items))
	for i, item := range items {
		s[i] = string(item)
	}
	return strings.Join(s, ", ")
}

// eventWait is one run of wait event. It compares what GitHub shows with what
// it showed on the first look, so it needs no one to tell it of an event.
type eventWait struct {
	headWatch
	since time.Time
	only  []eventKind

	// began is when the first look was, on GitHub's clock.
	began  time.Time
	first  *firstLook
	events eventList
	// until is the --since for what comes after events.
	until time.Time
}

// firstLook is what a wait began with.
type firstLook struct {
	timeline map[string]bool
	head     string
	// ciDone is when the last check had completed that nothing is new about, and
	// ciOpen is set while there is no such time, because CI had not finished.
	ciDone time.Time
	ciOpen bool
	// conflicted is nil until GitHub knows.
	conflicted *bool
}

func (w *eventWait) look(ctx context.Context) (done bool, again time.Duration, err error) {
	if err := w.refresh(ctx); err != nil {
		return false, 0, err
	}
	timeline, err := getPages(ctx, w.api, fmt.Sprintf("repos/%s/issues/%d/timeline", w.target.base, w.target.number), nil,
		func(p []timelineItem) []timelineItem { return p })
	if err != nil {
		return false, 0, err
	}
	now := w.api.Now()
	if w.first == nil {
		if !now.IsZero() && w.since.After(now) {
			return false, 0, futureSince(w.since, now)
		}
		w.began, w.first = now, w.begin(timeline)
	}
	events, err := w.timelineEvents(ctx, timeline)
	if err != nil {
		return false, 0, err
	}
	if w.head != w.first.head {
		events = append(events, prEvent{Kind: eventPush, URL: fmt.Sprintf("https://github.com/%s/commit/%s", w.target.base, w.head)})
	}
	ci, again, err := w.ciEvent(ctx)
	if err != nil {
		return false, 0, err
	}
	events = append(events, ci...)
	if w.conflictBegan() {
		events = append(events, prEvent{Kind: eventConflict, URL: w.url()})
	}
	if w.events = w.wanted(events); len(w.events) == 0 {
		return false, again, nil
	}
	// The next wait goes on after the last of these, not after now: CI may have
	// finished since, and be too young to trust.
	for _, e := range w.events {
		// GitHub tells the time of an event to the second.
		if e.At != nil && !e.At.Before(w.until) {
			w.until = e.At.Add(time.Second)
		}
	}
	return true, 0, nil
}

func (w *eventWait) wanted(events []prEvent) eventList {
	return slices.DeleteFunc(events, func(e prEvent) bool { return len(w.only) > 0 && !slices.Contains(w.only, e.Kind) })
}

func (w *eventWait) url() string {
	return fmt.Sprintf("https://github.com/%s/pull/%d", w.target.base, w.target.number)
}

// begin is the first look, with what counts from --since on left out.
func (w *eventWait) begin(timeline []timelineItem) *firstLook {
	f := &firstLook{timeline: map[string]bool{}, head: w.head, ciDone: w.since.Add(-time.Nanosecond)}
	for _, item := range timeline {
		if w.since.IsZero() || item.at().Before(w.since) {
			f.timeline[item.key()] = true
		}
	}
	if w.since.IsZero() {
		f.ciDone = lastCompleted(w.seen.checks)
	}
	f.ciOpen = !w.seen.checksState().finished()
	return f
}

// timelineItem is an entry of a pull request's timeline, in what the kinds of
// entry that wait event tells of have in common.
type timelineItem struct {
	ID    int64
	Event string
	// A review and a comment have a user, and a change of state an actor.
	User, Actor *github.User
	State       string
	Body        string
	CreatedAt   time.Time `json:"created_at"`
	SubmittedAt time.Time `json:"submitted_at"`
	HTMLURL     string    `json:"html_url"`
}

// key tells i from any other entry. A comment and a review could share an ID.
func (i timelineItem) key() string { return fmt.Sprint(i.Event, i.ID) }

func (i timelineItem) at() time.Time {
	if i.SubmittedAt.IsZero() {
		return i.CreatedAt
	}
	return i.SubmittedAt
}

// timelineEvents are the events of timeline that the first look did not have.
func (w *eventWait) timelineEvents(ctx context.Context, timeline []timelineItem) (eventList, error) {
	merged := slices.ContainsFunc(timeline, func(i timelineItem) bool { return i.Event == "merged" })
	var events eventList
	for _, i := range timeline {
		if w.first.timeline[i.key()] {
			continue
		}
		at := i.at()
		e := prEvent{At: &at, URL: cmp.Or(i.HTMLURL, w.url()), Author: optional(cmp.Or(i.User, i.Actor).GetLogin())}
		state, changed := stateEvents[i.Event]
		switch {
		case i.Event == "commented":
			e.Kind, e.Body = eventComment, &i.Body
		// The viewer's own draft review is there too, and submitted later.
		case i.Event == "reviewed" && !strings.EqualFold(i.State, "pending"):
			e.Kind, e.Body, e.State = eventReview, &i.Body, new(strings.ToLower(i.State))
			var err error
			if e.Comments, err = w.lineComments(ctx, i.ID); err != nil {
				return nil, err
			}
		// Merging closes too.
		case merged && i.Event == "closed":
			continue
		case changed:
			e.Kind, e.State = eventState, &state
		default:
			continue
		}
		events = append(events, e)
	}
	return events, nil
}

// lineComments are those of review id.
func (w *eventWait) lineComments(ctx context.Context, id int64) ([]lineComment, error) {
	all, err := getPages(ctx, w.api, fmt.Sprintf("repos/%s/pulls/%d/comments", w.target.base, w.target.number), nil,
		func(p []*github.PullRequestComment) []*github.PullRequestComment { return p })
	var comments []lineComment
	for _, c := range all {
		if c.GetPullRequestReviewID() == id {
			comments = append(comments, lineComment{Path: c.GetPath(), Line: c.Line, Body: c.GetBody(), URL: c.GetHTMLURL()})
		}
	}
	return comments, err
}

// ciEvent is the event that CI finished, if it has since the first look.
func (w *eventWait) ciEvent(ctx context.Context) (events eventList, again time.Duration, err error) {
	state, completed := w.seen.checksState(), lastCompleted(w.seen.checks)
	if !state.finished() {
		w.first.ciOpen = true
		return nil, 0, nil
	}
	if !w.first.ciOpen && w.head == w.first.head && !completed.After(w.first.ciDone) {
		return nil, 0, nil
	}
	due := time.Duration(0)
	if state == ciPassed {
		due = w.checksDue()
	}
	settled, again, err := w.settled(ctx, due)
	if !settled || err != nil {
		return nil, again, err
	}
	e := prEvent{Kind: eventCI, State: new(string(state)), Body: new(w.seen.checks.String()), URL: w.url() + "/checks"}
	if !completed.IsZero() {
		e.At = &completed
	}
	return eventList{e}, 0, nil
}

func lastCompleted(checks []ciCheck) time.Time {
	var last time.Time
	for _, c := range checks {
		if c.CompletedAt.After(last) {
			last = c.CompletedAt
		}
	}
	return last
}

// conflictBegan reports whether the pull request conflicts with its base and
// did not when GitHub last knew.
func (w *eventWait) conflictBegan() bool {
	if w.seen.pr == nil || slices.Contains([]string{"", "unknown"}, w.seen.pr.GetMergeableState()) {
		return false
	}
	now, before := w.seen.ciState() == ciConflict, w.first.conflicted
	w.first.conflicted = &now
	return now && before != nil && !*before
}

// resume is the --since with which another run continues this one, or empty
// when GitHub has not answered.
func (w *eventWait) resume() string {
	for _, t := range []time.Time{w.until, w.since, w.began} {
		if !t.IsZero() {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return ""
}

func (w *eventWait) view() waitView {
	v := w.headWatch.view("", "")
	if w.head != "" {
		v.title = fmt.Sprintf("Waiting for something to happen on #%d. CI: %s", w.target.number, w.seen.checksState())
	}
	return v
}

func (w *eventWait) result() waitEventResult {
	return waitEventResult{number: w.target.number, events: w.events, head: w.head, checks: w.seen.checks, elapsed: w.elapsed(), since: w.resume()}
}

func (w *eventWait) outcome() error { return nil }
