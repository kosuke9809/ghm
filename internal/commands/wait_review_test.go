package commands_test

import (
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kosuke9809/ghm/internal/output"
)

type person struct {
	login string
	id    int
}

func (p person) json() string {
	return fmt.Sprintf(`{"login":%q,"id":%d,"type":"User"}`, p.login, p.id)
}

var (
	alice = person{"alice", 1}
	bob   = person{"bob", 2}
	carol = person{"carol", 3}
	// Copilot goes by one login when its review is requested, and by another
	// as the author of the review.
	copilotAsked    = person{"Copilot", 175728472}
	copilotReviewer = person{"copilot-pull-request-reviewer[bot]", 175728472}
)

type submitted struct {
	id          int
	by          person
	state, body string
	// at is submitted_at, and empty for a draft.
	at string
}

type requestEvent struct {
	event string
	of    person
	at    string
}

// reviewWorld is the part of a ciWorld that has to do with reviews.
type reviewWorld struct {
	reviews   []submitted
	requested []person
	teams     []string
	events    []requestEvent
	// timeline and lineComments are what those endpoints list, as JSON.
	timeline, lineComments []string
	// users are what GET /users answers with, by path.
	users map[string]string
}

func (g *reviewWorld) rest(r *http.Request) (string, bool) {
	switch r.URL.Path {
	case "/repos/o/r/pulls/7/reviews":
		var reviews []string
		for _, v := range g.reviews {
			reviews = append(reviews, fmt.Sprintf(`{"id":%d,"user":%s,"state":%q,"body":%q,"submitted_at":%s,"html_url":"https://github.com/o/r/pull/7#pullrequestreview-%d"}`,
				v.id, v.by.json(), v.state, v.body, nullable(v.at), v.id))
		}
		return listPage(reviews, r), true
	case "/repos/o/r/issues/7/events":
		var events []string
		for i, e := range g.events {
			events = append(events, fmt.Sprintf(`{"id":%d,"event":%q,"requested_reviewer":%s,"created_at":%q}`, 9000+i, e.event, e.of.json(), e.at))
		}
		// Most events are about something else.
		return listPage(append(events, `{"id":1,"event":"labeled","created_at":"2026-01-01T00:00:00Z"}`), r), true
	}
	switch r.URL.Path {
	case "/repos/o/r/issues/7/timeline":
		return listPage(g.timeline, r), true
	case "/repos/o/r/pulls/7/comments":
		return listPage(g.lineComments, r), true
	}
	body, ok := g.users[r.URL.Path]
	return body, ok
}

// requests are the members of a pull request that say who is asked to review.
func (g *reviewWorld) requests() string {
	var people, teams []string
	for _, p := range g.requested {
		people = append(people, p.json())
	}
	for _, t := range g.teams {
		teams = append(teams, fmt.Sprintf(`{"slug":%q}`, t))
	}
	return fmt.Sprintf(`"requested_reviewers":[%s],"requested_teams":[%s]`, strings.Join(people, ","), strings.Join(teams, ","))
}

// listPage is the page of items that r asks for, as a bare array.
func listPage(items []string, r *http.Request) string {
	per, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	from := min(max(page-1, 0)*per, len(items))
	return "[" + strings.Join(items[from:min(from+per, len(items))], ",") + "]"
}

func (g *reviewWorld) drop(p person) {
	g.requested = slices.DeleteFunc(g.requested, func(q person) bool { return q.id == p.id })
}

func (g *reviewWorld) record(event string, p person) {
	g.events = append(g.events, requestEvent{event, p, "2026-01-01T00:00:00Z"})
}

func asks(people ...person) func(*ciWorld) {
	return func(g *ciWorld) {
		for _, p := range people {
			g.review.requested = append(g.review.requested, p)
			g.review.record("review_requested", p)
		}
	}
}

func asksTeam(slug string) func(*ciWorld) {
	return func(g *ciWorld) { g.review.teams = append(g.review.teams, slug) }
}

func withdraws(p person) func(*ciWorld) {
	return func(g *ciWorld) {
		g.review.drop(p)
		g.review.record("review_request_removed", p)
	}
}

// reviews submits a review. Whoever does so is no longer asked for one, and
// no event says so.
func reviews(p person, state, body string) func(*ciWorld) {
	return func(g *ciWorld) {
		g.review.drop(p)
		g.review.reviews = append(g.review.reviews, submitted{100 + len(g.review.reviews), p, state, body, "2026-01-01T00:00:00Z"})
	}
}

func exists(people ...person) func(*ciWorld) {
	return func(g *ciWorld) {
		if g.review.users == nil {
			g.review.users = map[string]string{}
		}
		for _, p := range people {
			g.review.users["/users/"+p.login] = p.json()
		}
	}
}

func nobodyAt(path string) func(*ciWorld) {
	return func(g *ciWorld) {
		g.brokenPath = path
		g.broken = func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"Not Found"}`)
		}
	}
}

type waitedReview struct {
	Number         int
	State          string
	Reviewers      []reviewerRow
	SkippedTeams   []string `json:"skipped_teams"`
	ElapsedSeconds int      `json:"elapsed_seconds"`
	Since          string
}

type reviewerRow struct {
	Reviewer, State string
	URL             string
	SubmittedAt     string `json:"submitted_at"`
}

// states are the reviewers and their states, in order.
func (w waitedReview) states() string {
	var s []string
	for _, r := range w.Reviewers {
		s = append(s, r.Reviewer+"="+r.State)
	}
	return strings.Join(s, " ")
}

func waitReview(t *testing.T, clock *fakeClock, api *waitServer, args ...string) (result, waitedReview) {
	t.Helper()
	got := run(t, opts{api: api.Server, clock: clock}, append([]string{"wait", "review", "7", "--json"}, args...)...)
	if got.stdout == "" {
		return got, waitedReview{}
	}
	return got, decode[waitedReview](t, got.stdout)
}

func TestWaitReviewEndsWhenTheReviewArrives(t *testing.T) {
	for _, tt := range []struct{ state, body, want string }{
		{"APPROVED", "", "approved"},
		{"COMMENTED", "looks fine", "commented"},
		{"DISMISSED", "", "dismissed"},
	} {
		t.Run(tt.state, func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock, change{0, exists(alice)}, change{25 * time.Second, reviews(alice, tt.state, tt.body)})

			got, w := waitReview(t, clock, api, "--from", "alice", "--timeout", "10m")

			want := waitedReview{Number: 7, State: "reviewed", SkippedTeams: []string{}, ElapsedSeconds: 30, Since: "2026-01-01T00:00:00Z", Reviewers: []reviewerRow{
				{"alice", tt.want, "https://github.com/o/r/pull/7#pullrequestreview-100", "2026-01-01T00:00:00Z"}}}
			if got.code != output.OK || got.stderr != "" || !reflect.DeepEqual(w, want) {
				t.Errorf("got %d %q\n%+v, want\n%+v", got.code, got.stderr, w, want)
			}
		})
	}
}

func TestWaitReviewChangesRequestedIsUnmet(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, change{0, exists(alice)}, change{10 * time.Second, reviews(alice, "CHANGES_REQUESTED", "no")})

	got, w := waitReview(t, clock, api, "--from", "alice", "--timeout", "10m")

	if got.code != output.Unmet || w.State != "changes_requested" || w.states() != "alice=changes_requested" || w.ElapsedSeconds != 10 {
		t.Errorf("got %d %+v", got.code, w)
	}
	if e := jsonError(t, got.stderr); e["kind"] != "changes_requested" || !strings.Contains(e["message"].(string), "alice") {
		t.Errorf("error = %v", e)
	}
}

// The clocks of this machine and GitHub may disagree by any amount.
func TestWaitReviewTellsNewReviewsWithoutAClock(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock,
		change{0, both(exists(alice), func(g *ciWorld) {
			g.review.reviews = []submitted{{5, alice, "CHANGES_REQUESTED", "old", "2030-01-01T00:00:00Z"}}
		})},
		change{30 * time.Second, func(g *ciWorld) {
			g.review.reviews = append(g.review.reviews, submitted{6, alice, "APPROVED", "", "2020-01-01T00:00:00Z"})
		}},
	)

	got, w := waitReview(t, clock, api, "--from", "alice", "--timeout", "10m")

	if got.code != output.OK || w.states() != "alice=approved" || w.ElapsedSeconds != 30 {
		t.Errorf("got %d %+v", got.code, w)
	}
}

// GitHub shows the viewer their own draft, with the id it keeps.
func TestWaitReviewCountsADraftOnceSubmitted(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	draft := submitted{id: 5, by: alice, state: "PENDING", body: "so far"}
	done := submitted{5, alice, "COMMENTED", "all of it", "2026-01-01T00:00:00Z"}
	api := waitAPI(t, clock,
		change{0, both(exists(alice), func(g *ciWorld) { g.review.reviews = []submitted{draft} })},
		change{30 * time.Second, func(g *ciWorld) { g.review.reviews = []submitted{done} }},
	)

	got, w := waitReview(t, clock, api, "--from", "alice", "--timeout", "10m")

	if got.code != output.OK || w.states() != "alice=commented" || w.ElapsedSeconds != 30 {
		t.Errorf("got %d %+v", got.code, w)
	}
}

func TestWaitReviewIgnoresWhatIsNotAReviewByThem(t *testing.T) {
	tests := map[string]func(*ciWorld){
		"a reply to a thread":              reviews(alice, "COMMENTED", ""),
		"a comment of blanks":              reviews(alice, "COMMENTED", " \n"),
		"someone else's review":            reviews(bob, "CHANGES_REQUESTED", "no"),
		"a new user of their former login": reviews(person{"alice", 99}, "APPROVED", ""),
	}
	for name, apply := range tests {
		t.Run(name, func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock, change{0, exists(alice)}, change{5 * time.Second, apply})

			got, w := waitReview(t, clock, api, "--from", "alice", "--timeout", "1m")

			if got.code != output.Timeout || w.State != "waiting" || w.states() != "alice=waiting" || w.ElapsedSeconds != 60 {
				t.Errorf("got %d %+v", got.code, w)
			}
			if e := jsonError(t, got.stderr); e["kind"] != "timeout" || !strings.Contains(e["hint"].(string), "same command again") {
				t.Errorf("error = %v", e)
			}
		})
	}
}

func TestWaitReviewGoesByTheLatestVerdict(t *testing.T) {
	tests := []struct {
		name   string
		states []string
		code   output.ExitCode
		want   string
	}{
		{"an approval replaces a request for changes", []string{"CHANGES_REQUESTED", "APPROVED"}, output.OK, "alice=approved"},
		{"a request for changes replaces an approval", []string{"APPROVED", "CHANGES_REQUESTED"}, output.Unmet, "alice=changes_requested"},
		{"a comment replaces neither", []string{"CHANGES_REQUESTED", "COMMENTED"}, output.Unmet, "alice=changes_requested"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock, change{0, exists(alice)},
				change{5 * time.Second, both(reviews(alice, tt.states[0], "one"), reviews(alice, tt.states[1], "two"))})

			if got, w := waitReview(t, clock, api, "--from", "alice", "--timeout", "1m"); got.code != tt.code || w.states() != tt.want {
				t.Errorf("got %d %+v, want %d %s", got.code, w, tt.code, tt.want)
			}
		})
	}
}

func TestWaitReviewReadsEveryPage(t *testing.T) {
	for _, old := range []int{100, 150, 250} {
		t.Run(strconv.Itoa(old), func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			var before []func(*ciWorld)
			for range old {
				before = append(before, reviews(alice, "CHANGES_REQUESTED", "old"))
			}
			api := waitAPI(t, clock, change{0, both(append(before, exists(alice))...)}, change{25 * time.Second, reviews(alice, "APPROVED", "")})

			got, w := waitReview(t, clock, api, "--from", "alice", "--timeout", "10m")

			if got.code != output.OK || w.states() != "alice=approved" || w.ElapsedSeconds != 30 {
				t.Errorf("got %d %+v", got.code, w)
			}
		})
	}
}

// No config and no GET /users, which answers 404 for Copilot.
func TestWaitReviewKnowsCopilot(t *testing.T) {
	for _, from := range []string{"copilot", "Copilot", "copilot-pull-request-reviewer[bot]"} {
		t.Run(from, func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock, change{0, asks(copilotAsked)}, change{25 * time.Second, reviews(copilotReviewer, "COMMENTED", "## Pull request overview")})

			got, w := waitReview(t, clock, api, "--from", from, "--timeout", "10m")

			if got.code != output.OK || got.stderr != "" || w.states() != from+"=commented" {
				t.Errorf("got %d %q %+v", got.code, got.stderr, w)
			}
		})
	}
}

func TestWaitReviewFromAConfiguredAlias(t *testing.T) {
	robot, oldRobot := person{"robot[bot]", 50}, person{"robot-old[bot]", 51}
	tests := []struct {
		name, bots, from string
		by               person
	}{
		{"an alias", "robot: ['robot[bot]']", "robot", robot},
		{"any login of an alias", "robot: ['robot[bot]', 'robot-old[bot]']", "robot", oldRobot},
		{"a login added to copilot", "copilot: ['Copilot', 'copilot-pull-request-reviewer[bot]', 'robot[bot]']", "copilot", robot},
		{"Copilot itself, with a login added", "copilot: ['robot[bot]']", "copilot", copilotReviewer},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			writeFile(t, ".ghm.yml", "review_bots:\n  "+tt.bots+"\n")
			clock := &fakeClock{}
			api := waitAPI(t, clock, change{0, exists(robot, oldRobot)}, change{10 * time.Second, reviews(tt.by, "COMMENTED", "done")})

			got, w := waitReview(t, clock, api, "--from", tt.from, "--timeout", "10m")

			if got.code != output.OK || got.stderr != "" || w.states() != tt.from+"=commented" {
				t.Errorf("got %d %q %+v", got.code, got.stderr, w)
			}
		})
	}
}

func TestWaitReviewWarnsOfAnUnknownLoginInAnAlias(t *testing.T) {
	githubRepo(t)
	writeFile(t, ".ghm.yml", "review_bots:\n  robot: ['Robot', 'robot[bot]']\n")
	clock := &fakeClock{}
	robot := person{"robot[bot]", 50}
	api := waitAPI(t, clock, change{0, both(exists(robot), nobodyAt("/users/Robot"))}, change{10 * time.Second, reviews(robot, "COMMENTED", "done")})

	got, w := waitReview(t, clock, api, "--from", "robot", "--timeout", "10m")

	if got.code != output.OK || w.states() != "robot=commented" || !strings.HasPrefix(got.stderr, "warning: ") || !strings.Contains(got.stderr, "Robot") {
		t.Errorf("got %d %q %+v", got.code, got.stderr, w)
	}
}

func TestWaitReviewStopsAtOnceWhenNobodyHasTheName(t *testing.T) {
	tests := []struct {
		name, config, from string
		world              func(*ciWorld)
	}{
		{"no such user", "", "nobody", nobodyAt("/users/nobody")},
		{"a team", "", "o/backend", nobodyAt("/users/o/backend")},
		{"an organization", "", "acme", func(g *ciWorld) {
			g.review.users = map[string]string{"/users/acme": `{"login":"acme","id":9,"type":"Organization"}`}
		}},
		{"an alias of no one", "review_bots:\n  robot: [nobody]\n", "robot", nobodyAt("/users/nobody")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			writeFile(t, ".ghm.yml", tt.config)
			clock := &fakeClock{}
			api := waitAPI(t, clock, change{0, tt.world})

			got, _ := waitReview(t, clock, api, "--from", tt.from, "--timeout", "10m")

			if got.code != output.NotFound || got.stdout != "" || clock.elapsed() != 0 {
				t.Errorf("got %d %q after %s", got.code, got.stdout, clock.elapsed())
			}
			if e := jsonError(t, got.stderr); e["kind"] != "not_found" || e["hint"] == "" {
				t.Errorf("error = %v", e)
			}
		})
	}
}

func TestWaitReviewRequestedWaitsForEveryoneAskedAtTheStart(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock,
		change{0, both(reviews(carol, "CHANGES_REQUESTED", "before"), asks(alice, copilotAsked))},
		change{5 * time.Second, asks(carol)},
		change{15 * time.Second, both(reviews(alice, "APPROVED", ""), reviews(carol, "CHANGES_REQUESTED", "still no"))},
		change{70 * time.Second, reviews(copilotReviewer, "COMMENTED", "overview")},
	)

	got, w := waitReview(t, clock, api, "--from", "requested", "--timeout", "10m")

	if got.code != output.OK || got.stderr != "" || w.State != "reviewed" || w.states() != "alice=approved Copilot=commented" || w.ElapsedSeconds != 100 {
		t.Errorf("got %d %q %+v", got.code, got.stderr, w)
	}
}

func TestWaitReviewRequestedStopsAtTheFirstRequestForChanges(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, change{0, asks(alice, bob)},
		change{5 * time.Second, reviews(alice, "COMMENTED", "reading")},
		change{25 * time.Second, reviews(alice, "CHANGES_REQUESTED", "no")})

	got, w := waitReview(t, clock, api, "--from", "requested", "--timeout", "10m")

	if got.code != output.Unmet || w.states() != "alice=changes_requested bob=waiting" || w.ElapsedSeconds != 30 {
		t.Errorf("got %d %+v", got.code, w)
	}
}

// GitHub takes whoever replies to a thread off the requested reviewers.
func TestWaitReviewRequestedDoesNotTakeAReplyForAWithdrawal(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, change{0, asks(alice)},
		change{5 * time.Second, reviews(alice, "COMMENTED", "")},
		change{50 * time.Second, reviews(alice, "APPROVED", "")})

	got, w := waitReview(t, clock, api, "--from", "requested", "--timeout", "10m")

	if got.code != output.OK || w.states() != "alice=approved" || w.ElapsedSeconds != 60 {
		t.Errorf("got %d %+v", got.code, w)
	}
}

func TestWaitReviewRequestedDropsTheWithdrawn(t *testing.T) {
	tests := []struct {
		name    string
		changes []change
		want    string
		elapsed int
	}{
		{"and waits for the rest", []change{{5 * time.Second, withdraws(alice)}, {25 * time.Second, reviews(bob, "APPROVED", "")}},
			"alice=withdrawn bob=approved", 30},
		{"and ends when the rest are done", []change{{5 * time.Second, reviews(bob, "APPROVED", "")}, {25 * time.Second, withdraws(alice)}},
			"alice=withdrawn bob=approved", 30},
		{"and no longer minds what they say", []change{{5 * time.Second, withdraws(alice)}, {15 * time.Second, reviews(alice, "CHANGES_REQUESTED", "no")},
			{25 * time.Second, reviews(bob, "APPROVED", "")}}, "alice=withdrawn bob=approved", 30},
		{"even when asked again", []change{{5 * time.Second, both(withdraws(alice), asks(alice))}, {25 * time.Second, reviews(bob, "APPROVED", "")}},
			"alice=withdrawn bob=approved", 30},
		{"but not who reviewed before that", []change{{5 * time.Second, reviews(alice, "APPROVED", "")},
			{15 * time.Second, both(asks(alice), withdraws(alice))}, {25 * time.Second, reviews(bob, "APPROVED", "")}},
			"alice=approved bob=approved", 30},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			// alice was once withdrawn before the wait, which must not count.
			start := change{0, both(asks(alice), withdraws(alice), asks(alice, bob))}
			api := waitAPI(t, clock, append([]change{start}, tt.changes...)...)

			got, w := waitReview(t, clock, api, "--from", "requested", "--timeout", "10m")

			if got.code != output.OK || w.State != "reviewed" || w.states() != tt.want || w.ElapsedSeconds != tt.elapsed {
				t.Errorf("got %d %+v", got.code, w)
			}
		})
	}
}

func TestWaitReviewRequestedWithNoOneLeft(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, change{0, asks(alice)}, change{5 * time.Second, withdraws(alice)})

	got, w := waitReview(t, clock, api, "--from", "requested", "--timeout", "10m")

	if got.code != output.Usage || w.State != "withdrawn" || w.states() != "alice=withdrawn" || w.ElapsedSeconds != 10 {
		t.Errorf("got %d %+v", got.code, w)
	}
	if e := jsonError(t, got.stderr); e["kind"] != "no_reviewers" || !strings.Contains(e["hint"].(string), "--from <login>") {
		t.Errorf("error = %v", e)
	}
}

func TestWaitReviewRequestedWithNoOneToWaitFor(t *testing.T) {
	for name, world := range map[string]func(*ciWorld){
		"no request":        func(*ciWorld) {},
		"a team":            asksTeam("backend"),
		"all have reviewed": both(asks(alice), reviews(alice, "APPROVED", "")),
	} {
		t.Run(name, func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock, change{0, world})

			got, _ := waitReview(t, clock, api, "--from", "requested", "--timeout", "10m")

			if got.code != output.Usage || got.stdout != "" || clock.elapsed() != 0 {
				t.Errorf("got %d %q after %s", got.code, got.stdout, clock.elapsed())
			}
			e := jsonError(t, got.stderr)
			if e["kind"] != "no_reviewers" || !strings.Contains(e["hint"].(string), "--from <login>") {
				t.Errorf("error = %v", e)
			}
			if name == "a team" && !strings.Contains(e["message"].(string), "o/backend") {
				t.Errorf("message %q does not name the team", e["message"])
			}
		})
	}
}

func TestWaitReviewRequestedSkipsTeamsWithAWarning(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, change{0, both(asks(alice), asksTeam("backend"))}, change{25 * time.Second, reviews(alice, "APPROVED", "")})

	got, w := waitReview(t, clock, api, "--from", "requested", "--timeout", "10m")

	if got.code != output.OK || w.states() != "alice=approved" || !reflect.DeepEqual(w.SkippedTeams, []string{"o/backend"}) {
		t.Errorf("got %d %+v", got.code, w)
	}
	if !strings.HasPrefix(got.stderr, "warning: ") || strings.Count(got.stderr, "o/backend") != 1 {
		t.Errorf("stderr = %q, want one warning that names o/backend", got.stderr)
	}
}

func TestWaitReviewPollsWithConditionalRequests(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, change{0, asks(alice)})

	waitReview(t, clock, api, "--from", "requested", "--timeout", "45s")

	// Four looks.
	for path, free := range map[string]int{"/repos/o/r/pulls/7/reviews": 3, "/repos/o/r/issues/7/events": 3, "/repos/o/r/pulls/7": 0} {
		if n := api.count("200 " + path); n != 1 || api.count("304 "+path) != free {
			t.Errorf("%s: %d answers of 200 and %d of 304, want 1 and %d", path, n, api.count("304 "+path), free)
		}
	}
}

// What was there before the wait is settled by the first reviews GitHub
// shows, even when the rest of the first look fails.
func TestWaitReviewMissesNothingWhileItRetries(t *testing.T) {
	for from, path := range map[string]string{"alice": "/users/alice", "requested": "/pulls/7"} {
		t.Run(from, func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock,
				change{0, both(exists(alice), asks(alice, bob), func(g *ciWorld) {
					g.brokenPath = path
					g.broken = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }
				})},
				// alice is still asked, as after a second request.
				change{5 * time.Second, both(reviews(alice, "CHANGES_REQUESTED", "no"), asks(alice))},
				change{10 * time.Second, func(g *ciWorld) { g.broken = nil }},
			)

			got, w := waitReview(t, clock, api, "--from", from, "--timeout", "10m")

			if got.code != output.Unmet || w.ElapsedSeconds != 10 || !strings.Contains(w.states(), "alice=changes_requested") {
				t.Errorf("got %d %q %+v", got.code, got.stderr, w)
			}
		})
	}
}

func TestWaitReviewTimeoutBeforeGitHubAnswers(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, change{0, func(g *ciWorld) {
		g.broken = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }
	}})

	got, w := waitReview(t, clock, api, "--from", "requested", "--timeout", "20s")

	if got.code != output.Timeout || w.State != "waiting" || w.Reviewers == nil || w.SkippedTeams == nil {
		t.Errorf("got %d %q", got.code, got.stdout)
	}
	if e := jsonError(t, got.stderr); !strings.Contains(e["message"].(string), "503") {
		t.Errorf("error = %v", e)
	}
}

func TestWaitReviewNeedsFromAndAUsableTimeout(t *testing.T) {
	githubRepo(t)
	for _, tt := range []struct {
		args []string
		says string
	}{
		{[]string{"--timeout", "1m"}, "from"},
		{[]string{"--from", "", "--timeout", "1m"}, "--from"},
		{[]string{"--from", "alice"}, "timeout"},
		{[]string{"--from", "alice", "--timeout", "0"}, "--timeout"},
	} {
		got := run(t, opts{}, append([]string{"wait", "review", "7"}, tt.args...)...)

		if got.code != output.Usage || !strings.Contains(got.stderr, tt.says) {
			t.Errorf("%v: got %d %q, want 2 naming %s", tt.args, got.code, got.stderr, tt.says)
		}
	}
}

func TestWaitReviewReadsTheUsersConfigToo(t *testing.T) {
	githubRepo(t)
	dir, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "ghm", "config.yml"), "review_bots: 3\n")

	if got := run(t, opts{}, "wait", "review", "7", "--from", "alice", "--timeout", "1m"); got.code != output.Usage || !strings.Contains(got.stderr, "config.yml") {
		t.Errorf("got %d %q", got.code, got.stderr)
	}
}

func TestWaitReviewReportsProgressOnlyToATerminal(t *testing.T) {
	for _, terminal := range []bool{true, false} {
		t.Run(fmt.Sprint(terminal), func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock, change{0, asks(alice, bob)},
				change{5 * time.Second, reviews(alice, "APPROVED", "")}, change{50 * time.Second, reviews(bob, "APPROVED", "")})

			got := run(t, opts{api: api.Server, clock: clock, errTerminal: terminal}, "wait", "review", "7", "--from", "requested", "--timeout", "10m")

			want := ""
			if terminal {
				want = "alice waiting, bob waiting\nalice approved, bob waiting\nalice approved, bob approved\n"
			}
			if got.code != output.OK || got.stderr != want {
				t.Errorf("stderr = %q, want %q", got.stderr, want)
			}
			if stdout := "state:\treviewed\nreviewers:\talice approved, bob approved\n"; got.stdout != stdout {
				t.Errorf("stdout = %q, want %q", got.stdout, stdout)
			}
		})
	}
}

func TestWaitReviewShowsThatAnApprovalWasDismissed(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, change{0, asks(alice, bob)},
		change{5 * time.Second, reviews(alice, "APPROVED", "")},
		change{25 * time.Second, both(func(g *ciWorld) { g.review.reviews[0].state = "DISMISSED" }, reviews(bob, "APPROVED", ""))})

	if got, w := waitReview(t, clock, api, "--from", "requested", "--timeout", "10m"); got.code != output.OK || w.states() != "alice=dismissed bob=approved" {
		t.Errorf("got %d %+v", got.code, w)
	}
}

// at is a change whose reviews and events have the time d after the test
// began, on GitHub's clock.
func at(d time.Duration, apply func(*ciWorld)) change {
	return change{d, func(g *ciWorld) {
		reviews, events := len(g.review.reviews), len(g.review.events)
		apply(g)
		for i := range g.review.reviews[reviews:] {
			g.review.reviews[reviews+i].at = githubTime(d + g.skew)
		}
		for i := range g.review.events[events:] {
			g.review.events[events+i].at = githubTime(d + g.skew)
		}
	}}
}

func githubTime(d time.Duration) string { return (&fakeClock{passed: d}).Now().Format(time.RFC3339) }

func skewed(d time.Duration) change { return change{-24 * time.Hour, func(g *ciWorld) { g.skew = d }} }

// assertResumes checks that a run that timed out gives since as the --since to
// go on with.
func assertResumes(t *testing.T, got result, w waitedReview, since string) {
	t.Helper()
	if got.code != output.Timeout || w.Since != since {
		t.Errorf("got %d with since %q, want 124 with %q", got.code, w.Since, since)
	}
	if hint := jsonError(t, got.stderr)["hint"]; hint != "run the same command again with --since "+since+" to keep waiting" {
		t.Errorf("hint = %q, want it to give %s", hint, since)
	}
}

func TestWaitReviewRerunsLoseNoReview(t *testing.T) {
	for _, skew := range []time.Duration{0, 90 * time.Minute, -90 * time.Minute} {
		for _, from := range []string{"alice", "requested"} {
			t.Run(fmt.Sprint(from, skew), func(t *testing.T) {
				githubRepo(t)
				clock := &fakeClock{}
				api := waitAPI(t, clock, skewed(skew),
					at(-time.Hour, both(exists(alice), asks(alice, bob), reviews(alice, "CHANGES_REQUESTED", "before"), asks(alice))),
					at(65*time.Second, reviews(alice, "CHANGES_REQUESTED", "in between")))

				got, w := waitReview(t, clock, api, "--from", from, "--timeout", "1m")
				assertResumes(t, got, w, githubTime(skew))
				_ = clock.Sleep(t.Context(), 10*time.Second)
				got, w = waitReview(t, clock, api, "--from", from, "--timeout", "1m", "--since", w.Since)

				if got.code != output.Unmet || w.ElapsedSeconds != 0 || !strings.Contains(w.states(), "alice=changes_requested") {
					t.Errorf("got %d %+v", got.code, w)
				}
			})
		}
	}
}

func TestWaitReviewSinceIsRepeatedAsGiven(t *testing.T) {
	for _, since := range []string{"2025-12-31T23:00:00Z", "2026-01-01T08:00:00+09:00"} {
		githubRepo(t)
		clock := &fakeClock{}
		api := waitAPI(t, clock, change{0, exists(alice)})

		got, w := waitReview(t, clock, api, "--from", "alice", "--timeout", "30s", "--since", since)

		assertResumes(t, got, w, since)
	}
}

// The wait begins with the command, not with the first reviews GitHub shows.
func TestWaitReviewKnowsWhenItBegan(t *testing.T) {
	for _, outage := range []time.Duration{0, 10 * time.Second, 65 * time.Second} {
		t.Run(fmt.Sprint(outage), func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock, skewed(time.Hour),
				at(0, both(exists(alice), func(g *ciWorld) {
					_ = clock.Sleep(t.Context(), 3*time.Second)
					g.broken = func(w http.ResponseWriter, _ *http.Request) {
						w.Header().Set("Date", clock.Now().Add(g.skew).Format(http.TimeFormat))
						w.WriteHeader(http.StatusBadGateway)
					}
				})),
				at(min(outage, 2*time.Second), reviews(alice, "APPROVED", "")),
				change{outage, func(g *ciWorld) { g.broken = nil }})

			got, w := waitReview(t, clock, api, "--from", "alice", "--timeout", "1m")
			assertResumes(t, got, w, githubTime(time.Hour))

			if got, w = waitReview(t, clock, api, "--from", "alice", "--timeout", "1m", "--since", w.Since); got.code != output.OK {
				t.Errorf("got %d %+v", got.code, w)
			}
		})
	}
}

func TestWaitReviewTakesSinceWhenGitHubDoesNotTellTheTime(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, change{0, both(exists(alice), func(g *ciWorld) {
		g.brokenPath = "/reviews"
		g.broken = func(w http.ResponseWriter, _ *http.Request) {
			w.Header()["Date"] = nil
			fmt.Fprintf(w, `[{"id":1,"user":%s,"state":"APPROVED","submitted_at":"2025-12-31T23:30:00Z"}]`, alice.json())
		}
	})})

	if got, w := waitReview(t, clock, api, "--from", "alice", "--timeout", "1m", "--since", "2025-12-31T23:00:00Z"); got.code != output.OK || w.states() != "alice=approved" {
		t.Errorf("got %d %q %+v", got.code, got.stderr, w)
	}
}

func TestWaitReviewWithNoAnswerHasNoSince(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, change{0, func(g *ciWorld) {
		g.broken = func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }
	}})

	got, _ := waitReview(t, clock, api, "--from", "alice", "--timeout", "20s")

	if got.code != output.Timeout || !strings.Contains(got.stdout, `"since":null`) || strings.Contains(got.stderr, "--since") {
		t.Errorf("got %d %q %q", got.code, got.stdout, got.stderr)
	}
}

// GitHub gives the time of a review in whole seconds, rounded down.
func TestWaitReviewSinceIncludesItsSecond(t *testing.T) {
	for since, code := range map[string]output.ExitCode{
		"2025-12-31T23:59:29Z":      output.OK,
		"2025-12-31T23:59:30Z":      output.OK,
		"2025-12-31T23:59:30.9Z":    output.OK,
		"2026-01-01T08:59:30+09:00": output.OK,
		"2025-12-31T23:59:31Z":      output.Timeout,
	} {
		t.Run(since, func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock, at(-30*time.Second, both(exists(alice), reviews(alice, "APPROVED", ""))))

			if got, w := waitReview(t, clock, api, "--from", "alice", "--timeout", "20s", "--since", since); got.code != code {
				t.Errorf("got %d %+v, want %d", got.code, w, code)
			}
		})
	}
}

func TestWaitReviewSinceMustBeATimeInThePast(t *testing.T) {
	tests := []struct {
		since string
		skew  time.Duration
		code  output.ExitCode
	}{
		{"yesterday", 0, output.Usage},
		{"", 0, output.Usage},
		{"2025-12-31", 0, output.Usage},
		{"2025-12-31T10:00:00", 0, output.Usage},
		{"2026-01-01T00:00:01Z", 0, output.Usage},
		{"2026-01-01T00:00:00Z", 0, output.OK},
		// GitHub's clock decides, since the hint gives its time.
		{"2026-01-01T00:30:00Z", time.Hour, output.OK},
		{"2025-12-31T23:30:00Z", -time.Hour, output.Usage},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.since, tt.skew), func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock, skewed(tt.skew), at(0, both(exists(alice), reviews(alice, "APPROVED", ""))))

			got, _ := waitReview(t, clock, api, "--from", "alice", "--timeout", "1m", "--since", tt.since)

			if got.code != tt.code || clock.elapsed() != 0 {
				t.Errorf("got %d %q after %s, want %d", got.code, got.stderr, clock.elapsed(), tt.code)
			}
			if tt.code == output.Usage && (got.stdout != "" || !strings.Contains(got.stderr, "--since")) {
				t.Errorf("got %q %q, want an error about --since", got.stdout, got.stderr)
			}
		})
	}
}

// Every case is what happened by the time of a rerun whose --since is an hour
// before it. bob is asked all along.
func TestWaitReviewRequestedSince(t *testing.T) {
	const h, m = time.Hour, time.Minute
	tests := []struct {
		name  string
		world []change
		code  output.ExitCode
		want  string
	}{
		{"a review since then", []change{at(-2*h, asks(alice)), at(-30*m, reviews(alice, "APPROVED", ""))},
			output.Timeout, "bob=waiting alice=approved"},
		{"a request for changes since then", []change{at(-2*h, asks(alice)), at(-30*m, reviews(alice, "CHANGES_REQUESTED", "no"))},
			output.Unmet, "bob=waiting alice=changes_requested"},
		{"asked and reviewed since then", []change{at(-40*m, asks(alice)), at(-30*m, reviews(alice, "CHANGES_REQUESTED", "no"))},
			output.Unmet, "bob=waiting alice=changes_requested"},
		{"asked and reviewed in the second of --since", []change{at(-h, both(asks(alice), reviews(alice, "CHANGES_REQUESTED", "no")))},
			output.Unmet, "bob=waiting alice=changes_requested"},
		{"asked again and reviewed since then", []change{at(-3*h, asks(alice)), at(-150*m, reviews(alice, "CHANGES_REQUESTED", "old")), at(-2*h, asks(alice)), at(-30*m, reviews(alice, "APPROVED", ""))},
			output.Timeout, "bob=waiting alice=approved"},
		{"Copilot, by its two names", []change{at(-2*h, asks(copilotAsked)), at(-30*m, reviews(copilotReviewer, "COMMENTED", "overview"))},
			output.Timeout, "bob=waiting Copilot=commented"},
		{"only a reply since then", []change{at(-2*h, asks(alice)), at(-30*m, reviews(alice, "COMMENTED", ""))},
			output.Timeout, "bob=waiting alice=waiting"},
		{"never asked", []change{at(-30*m, reviews(alice, "CHANGES_REQUESTED", "no"))},
			output.Timeout, "bob=waiting"},
		{"no longer asked by then, after a review", []change{at(-3*h, asks(alice)), at(-2*h, reviews(alice, "APPROVED", "")), at(-30*m, reviews(alice, "CHANGES_REQUESTED", "no"))},
			output.Timeout, "bob=waiting"},
		{"no longer asked by then, after a withdrawal", []change{at(-3*h, asks(alice)), at(-2*h, withdraws(alice)), at(-30*m, reviews(alice, "CHANGES_REQUESTED", "no"))},
			output.Timeout, "bob=waiting"},
		{"withdrawn since then", []change{at(-2*h, asks(alice)), at(-30*m, withdraws(alice))},
			output.Timeout, "bob=waiting alice=withdrawn"},
		{"withdrawn since then, and reviewed anyway", []change{at(-2*h, asks(alice)), at(-30*m, withdraws(alice)), at(-20*m, reviews(alice, "CHANGES_REQUESTED", "no"))},
			output.Timeout, "bob=waiting alice=withdrawn"},
		{"withdrawn since then, and asked again", []change{at(-2*h, asks(alice)), at(-30*m, withdraws(alice)), at(-20*m, asks(alice))},
			output.Timeout, "bob=waiting alice=withdrawn"},
		{"reviewed since then, and withdrawn after another request", []change{at(-2*h, asks(alice)), at(-30*m, reviews(alice, "CHANGES_REQUESTED", "no")), at(-20*m, asks(alice)), at(-10*m, withdraws(alice))},
			output.Unmet, "bob=waiting alice=changes_requested"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			githubRepo(t)
			clock := &fakeClock{}
			api := waitAPI(t, clock, append([]change{at(-24*h, asks(bob))}, tt.world...)...)

			if got, w := waitReview(t, clock, api, "--from", "requested", "--timeout", "20s", "--since", githubTime(-h)); got.code != tt.code || w.states() != tt.want {
				t.Errorf("got %d %s, want %d %s", got.code, w.states(), tt.code, tt.want)
			}
		})
	}
}

func TestWaitReviewRequestedSinceEndsWhenAllHaveReviewed(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, at(-2*time.Hour, asks(alice, bob, carol)), at(-30*time.Minute, reviews(alice, "APPROVED", "")),
		at(5*time.Second, withdraws(carol)), at(25*time.Second, reviews(bob, "COMMENTED", "fine")))

	got, w := waitReview(t, clock, api, "--from", "requested", "--timeout", "10m", "--since", githubTime(-time.Hour))

	if got.code != output.OK || w.states() != "bob=commented carol=withdrawn alice=approved" || w.ElapsedSeconds != 30 {
		t.Errorf("got %d %+v", got.code, w)
	}
}

func TestWaitReviewRequestedSinceWithNoOneToWaitFor(t *testing.T) {
	githubRepo(t)
	clock := &fakeClock{}
	api := waitAPI(t, clock, at(-2*time.Hour, asks(alice)), at(-90*time.Minute, reviews(alice, "APPROVED", "")))

	got, _ := waitReview(t, clock, api, "--from", "requested", "--timeout", "10m", "--since", githubTime(-time.Hour))

	if got.code != output.Usage || jsonError(t, got.stderr)["kind"] != "no_reviewers" {
		t.Errorf("got %d %q", got.code, got.stderr)
	}
}
