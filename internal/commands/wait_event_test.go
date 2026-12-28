package commands_test

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kosuke9809/ghm/internal/output"
)

type waitedEvent struct {
	Events []struct {
		Kind, State, Author, At, Body, URL string
		Comments                           []struct {
			Path string
			Line *int
			Body string
		}
	}
	HeadSHA string `json:"head_sha"`
	Since   string
}

// told is each event as KIND STATE AUTHOR BODY.
func (w waitedEvent) told() []string {
	told := []string{}
	for _, e := range w.Events {
		told = append(told, strings.Join(strings.Fields(strings.Join([]string{e.Kind, e.State, e.Author, e.Body}, " ")), " "))
	}
	return told
}

func waitEvent(t *testing.T, clock *fakeClock, api *waitServer, args ...string) (result, waitedEvent) {
	t.Helper()
	got := run(t, opts{api: api.Server, clock: clock}, append([]string{"wait", "event", "7", "--json"}, args...)...)
	if got.stdout == "" {
		return got, waitedEvent{}
	}
	return got, decode[waitedEvent](t, got.stdout)
}

// clockAt is the time on GitHub's clock seconds after the test began.
func clockAt(seconds int) string {
	return time.Date(2026, 1, 1, 0, 0, seconds, 0, time.UTC).Format(time.RFC3339)
}

func commented(id, seconds int, body string) string {
	return fmt.Sprintf(`{"id":%d,"event":"commented","user":{"login":"octocat"},"actor":{"login":"octocat"},"created_at":%q,"html_url":"https://github.com/o/r/pull/7#issuecomment-%d","body":%q}`, id, clockAt(seconds), id, body)
}

func reviewedAs(state string, id, seconds int, body string) string {
	return fmt.Sprintf(`{"id":%d,"event":"reviewed","user":{"login":"octocat"},"submitted_at":%q,"state":%q,"html_url":"https://github.com/o/r/pull/7#pullrequestreview-%d","body":%s}`, id, clockAt(seconds), state, id, nullable(body))
}

func became(event string, id, seconds int) string {
	return fmt.Sprintf(`{"id":%d,"event":%q,"actor":{"login":"octocat"},"created_at":%q}`, id, event, clockAt(seconds))
}

func timeline(items ...string) func(*ciWorld) {
	return func(g *ciWorld) { g.review.timeline = append(g.review.timeline, items...) }
}

func finished(name, conclusion string, seconds int) checkRunOf {
	c := check(name, "completed", conclusion)
	c.completedAt = clockAt(seconds)
	return c
}

func TestWaitEventSaysWhatHappened(t *testing.T) {
	running := ci(newSHA, "in_progress", check("test", "in_progress", ""))
	for name, tc := range map[string]struct {
		happens func(*ciWorld)
		want    []string
	}{
		"comment":          {timeline(commented(1, 15, "Please rename it.")), []string{"comment octocat Please rename it."}},
		"two at once":      {timeline(commented(1, 14, "One"), commented(2, 15, "Two")), []string{"comment octocat One", "comment octocat Two"}},
		"review":           {timeline(reviewedAs("changes_requested", 1, 15, "No")), []string{"review changes_requested octocat No"}},
		"merged":           {timeline(became("merged", 1, 15), became("closed", 2, 15)), []string{"state merged octocat"}},
		"closed":           {timeline(became("closed", 1, 15)), []string{"state closed octocat"}},
		"ready for review": {timeline(became("ready_for_review", 1, 15)), []string{"state ready_for_review octocat"}},
		"push":             {headIs(oldSHA), []string{"push"}},
		"CI failed":        {ci(newSHA, "in_progress", finished("test", "failure", 15), check("lint", "in_progress", "")), []string{"ci failed 1 fail, 1 pending"}},
		"CI passed":        {ci(newSHA, "completed", finished("test", "success", 15)), []string{"ci passed 1 pass"}},
		"conflict":         {func(g *ciWorld) { g.mergeable = "dirty" }, []string{"conflict"}},
	} {
		t.Run(name, func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			// What was there before is not told, nor is what is no event.
			before := timeline(commented(100, 0, "Old"), reviewedAs("approved", 101, 0, ""), became("reopened", 102, 0))
			api := waitAPI(t, clock,
				change{0, both(headIs(newSHA), running, before)},
				change{5 * time.Second, timeline(became("labeled", 103, 5), reviewedAs("pending", 104, 5, "Draft"), `{"event":"committed","sha":"abc"}`)},
				change{15 * time.Second, tc.happens},
			)

			got, w := waitEvent(t, clock, api, "--timeout", "9m")

			if got.code != output.OK || !slices.Equal(w.told(), tc.want) {
				t.Errorf("got %d %q %s, want %q", got.code, w.told(), got.stderr, tc.want)
			}
		})
	}
}

func TestWaitEventGivesAReviewWithItsLineComments(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, change{0, headIs(newSHA)}, change{5 * time.Second, both(timeline(reviewedAs("commented", 9, 5, "")), func(g *ciWorld) {
		g.review.lineComments = []string{
			`{"pull_request_review_id":8,"path":"old.go","line":1,"body":"Older"}`,
			`{"pull_request_review_id":9,"path":"a.go","line":3,"body":"Rename"}`,
			`{"pull_request_review_id":9,"path":"b.go","line":null,"body":"Gone"}`,
		}
	})})

	_, w := waitEvent(t, clock, api, "--timeout", "9m")

	if len(w.Events) != 1 || len(w.Events[0].Comments) != 2 {
		t.Fatalf("got %+v, want a review with two comments", w)
	}
	a, b := w.Events[0].Comments[0], w.Events[0].Comments[1]
	if a.Path != "a.go" || a.Line == nil || *a.Line != 3 || a.Body != "Rename" || b.Path != "b.go" || b.Line != nil {
		t.Errorf("got %+v and %+v", a, b)
	}
}

func TestWaitEventOnlyWaitsForTheKindsAskedFor(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, change{0, headIs(newSHA)},
		change{5 * time.Second, both(headIs(oldSHA), timeline(commented(1, 5, "Hi")))},
		change{25 * time.Second, timeline(reviewedAs("approved", 2, 25, "Good"))})

	if _, w := waitEvent(t, clock, api, "--timeout", "9m", "--only", "review,state"); !slices.Equal(w.told(), []string{"review approved octocat Good"}) {
		t.Errorf("got %q", w.told())
	}
	if got, _ := waitEvent(t, clock, api, "--timeout", "9m", "--only", "reviews"); got.code != output.Usage || !strings.Contains(got.stderr, "comment, review, state, push, ci, conflict") {
		t.Errorf("got %d %s", got.code, got.stderr)
	}
}

// Each wait goes on from the since of the last one, and nothing is told twice
// or left out.
func TestWaitEventGoesOnFromSince(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock,
		change{0, both(headIs(newSHA), ci(newSHA, "in_progress", check("test", "in_progress", "")), timeline(commented(1, 0, "Before")))},
		// CI passed just before the comment is seen, too young to trust then.
		change{8 * time.Second, both(timeline(commented(2, 7, "First")), ci(newSHA, "completed", finished("test", "success", 8)), func(g *ciWorld) { g.updated = 8 * time.Second })},
	)

	_, first := waitEvent(t, clock, api, "--timeout", "9m")
	if want := []string{"comment octocat First"}; !slices.Equal(first.told(), want) || first.Since != clockAt(8) {
		t.Fatalf("got %q since %s, want %q since %s", first.told(), first.Since, want, clockAt(8))
	}
	_, second := waitEvent(t, clock, api, "--timeout", "9m", "--since", first.Since)
	if want := []string{"ci passed 1 pass"}; !slices.Equal(second.told(), want) || second.Since != clockAt(9) {
		t.Fatalf("got %q since %s, want %q since %s", second.told(), second.Since, want, clockAt(9))
	}
	got, third := waitEvent(t, clock, api, "--timeout", "1m", "--since", second.Since)
	if got.code != output.Timeout || len(third.Events) != 0 || third.Since != clockAt(9) {
		t.Errorf("got %d %q since %s, want a timeout", got.code, third.told(), third.Since)
	}
	if e := jsonError(t, got.stderr); !strings.Contains(e["hint"].(string), "--since "+clockAt(9)) {
		t.Errorf("error = %v", e)
	}
}

func TestWaitEventDoesNotTellOfCIThatHadFinished(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, change{0, both(headIs(newSHA), ci(newSHA, "completed", finished("test", "success", 0)))},
		change{50 * time.Second, ci(newSHA, "completed", finished("test", "failure", 50))})

	_, w := waitEvent(t, clock, api, "--timeout", "9m")

	if want := []string{"ci failed 1 fail"}; !reflect.DeepEqual(w.told(), want) {
		t.Errorf("got %q, want only the new run's %q", w.told(), want)
	}
}

func TestWaitEventRejectsASinceInTheFuture(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, change{0, headIs(newSHA)})

	if got, _ := waitEvent(t, clock, api, "--timeout", "9m", "--since", clockAt(3600)); got.code != output.Usage || !strings.Contains(got.stderr, "in the future") {
		t.Errorf("got %d %s", got.code, got.stderr)
	}
}
