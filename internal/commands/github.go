package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/google/go-github/v93/github"

	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

// The GraphQL values below print with --json in the shapes gh prints them.

// actor is queried with actorFields. gh prints a user as {id,is_bot,login,name}
// and any other actor, such as an app, as {is_bot:true,login:"app/LOGIN"}.
type actor struct {
	Login, ID, Name string
}

const actorFields = `login ...on User{id name}`

func (a actor) MarshalJSON() ([]byte, error) {
	if a.ID == "" {
		return json.Marshal(map[string]any{"is_bot": true, "login": "app/" + a.Login})
	}
	return json.Marshal(map[string]any{"id": a.ID, "is_bot": false, "login": a.Login, "name": a.Name})
}

func (a actor) String() string { return a.Login }

type label struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Color       string `json:"color"`
}

func (l label) String() string { return l.Name }

type user struct {
	DatabaseID int    `json:"databaseId"`
	ID         string `json:"id"`
	Login      string `json:"login"`
	Name       string `json:"name"`
}

func (u user) String() string { return u.Login }

// repository is a repository in output that spans several.
type repository struct {
	Name          string `json:"name"`
	NameWithOwner string `json:"nameWithOwner"`
}

func (r repository) String() string { return r.NameWithOwner }

// repositoryAt is the repository whose name ends s, its full name or the URL
// GitHub's API has for it.
func repositoryAt(s string) repository {
	parts := strings.Split(s, "/")
	return repository{parts[len(parts)-1], strings.Join(parts[max(0, len(parts)-2):], "/")}
}

type milestone struct {
	Number      int     `json:"number"`
	Title       string  `json:"title"`
	Description string  `json:"description"`
	DueOn       *string `json:"dueOn"`
}

func (m milestone) String() string { return m.Title }

type comment struct {
	ID                  string         `json:"id"`
	Author              login          `json:"author"`
	AuthorAssociation   string         `json:"authorAssociation"`
	Body                string         `json:"body"`
	CreatedAt           string         `json:"createdAt"`
	IncludesCreatedEdit bool           `json:"includesCreatedEdit"`
	IsMinimized         bool           `json:"isMinimized"`
	MinimizedReason     string         `json:"minimizedReason"`
	ReactionGroups      reactionGroups `json:"reactionGroups"`
	URL                 string         `json:"url,omitempty"`
	ViewerDidAuthor     bool           `json:"viewerDidAuthor"`
}

type login struct {
	Login string `json:"login"`
}

func (l login) String() string { return l.Login }

type reactionGroup struct {
	Content string `json:"content"`
	Users   struct {
		TotalCount int `json:"totalCount"`
	} `json:"users"`
}

// reactionGroups prints, as gh does, only the reactions someone gave.
type reactionGroups []reactionGroup

func (rs reactionGroups) MarshalJSON() ([]byte, error) {
	used := []reactionGroup{}
	for _, r := range rs {
		if r.Users.TotalCount > 0 {
			used = append(used, r)
		}
	}
	return json.Marshal(used)
}

func printComments(w io.Writer, comments []comment) {
	for _, c := range comments {
		fmt.Fprintf(w, "--\nauthor:\t%s\ncreatedAt:\t%s\nurl:\t%s\n\n%s\n", c.Author, c.CreatedAt, c.URL, c.Body)
	}
}

const (
	commentsFields = `comments(first:100){nodes{id author{login} authorAssociation body createdAt includesCreatedEdit ` +
		`isMinimized minimizedReason reactionGroups{content users{totalCount}} url viewerDidAuthor}}`
	labelsFields    = `labels(first:100){nodes{id name description color}}`
	assigneesFields = `assignees(first:100){nodes{id databaseId login name}}`
	milestoneFields = `milestone{number title description dueOn}`
	pageInfoFields  = `pageInfo{hasNextPage endCursor}`
)

// list prints for a person as its items joined by commas.
type list[T fmt.Stringer] []T

func (l list[T]) String() string {
	s := make([]string, len(l))
	for i, v := range l {
		s[i] = v.String()
	}
	return strings.Join(s, ", ")
}

type connection[T any] struct {
	Nodes      []T
	TotalCount int
	PageInfo   struct {
		HasNextPage bool
		EndCursor   string
	}
}

// paginate collects up to limit nodes, or all of them when limit is 0, asking
// page for at most 100 at a time. after is nil for the first page.
func paginate[T any](limit int, page func(first int, after *string) (connection[T], error)) ([]T, error) {
	all := []T{}
	var after *string
	for {
		first := 100
		if limit > 0 {
			first = min(first, limit-len(all))
		}
		conn, err := page(first, after)
		if err != nil {
			return nil, err
		}
		all = append(all, conn.Nodes...)
		if !conn.PageInfo.HasNextPage || (limit > 0 && len(all) >= limit) {
			return all, nil
		}
		after = &conn.PageInfo.EndCursor
	}
}

// listFilter holds the flags of pr list and issue list.
type listFilter struct {
	state                                       string
	author, assignee, mention, milestone, query string
	base, head                                  string
	labels                                      []string
	limit                                       int
}

// needsSearch reports whether f filters by more than the state, base and head
// that a repository's own pullRequests and issues connections take. gh uses
// the search API then, which also understands @me.
func (f listFilter) needsSearch() bool {
	return f.author != "" || f.assignee != "" || f.mention != "" || f.milestone != "" || f.query != "" || len(f.labels) > 0
}

// searchQuery is the search query gh builds from f for kind "pr" or "issue".
func (f listFilter) searchQuery(base repo.Repo, kind string) string {
	var q []string
	if f.query != "" {
		q = append(q, f.query)
	}
	add := func(key, value string) {
		if value != "" {
			q = append(q, key+":"+searchValue(value))
		}
	}
	add("assignee", f.assignee)
	add("author", f.author)
	add("base", f.base)
	add("head", f.head)
	if f.state == "merged" {
		add("is", "merged")
	}
	for _, l := range f.labels {
		add("label", l)
	}
	add("mentions", f.mention)
	add("milestone", f.milestone)
	add("repo", base.String())
	if f.state == "open" || f.state == "closed" {
		add("state", f.state)
	}
	add("type", kind)
	return strings.Join(q, " ")
}

// searchValue quotes s, as gh does, when it holds a quote or a character that
// ends a term in a GitHub search query, so that the rest of s cannot become
// another term.
func searchValue(s string) string {
	if strings.ContainsAny(s, " \"\t\r\n") {
		return strconv.Quote(s)
	}
	return s
}

// none says that no what in base passed f.
func (f listFilter) none(what string, base repo.Repo) string {
	if f.state != "all" {
		what = f.state + " " + what
	}
	s := fmt.Sprintf("No %s in %s", what, base)
	if f.needsSearch() || f.base != "" || f.head != "" {
		s += " match these filters"
	}
	return s
}

func (f listFilter) check(states map[string][]string) error {
	if _, ok := states[f.state]; !ok {
		return output.UsageError(fmt.Sprintf("invalid --state %q", f.state), "use one of "+strings.Join(slices.Sorted(maps.Keys(states)), ", "))
	}
	if f.limit < 1 {
		return output.UsageError(fmt.Sprintf("invalid --limit %d", f.limit), "use a number of 1 or more")
	}
	return nil
}

// tableOf returns fields with the named ones first, in that order, as the
// table fields.
func tableOf[T any](fields []output.Field[T], names ...string) []output.Field[T] {
	var shown, rest []output.Field[T]
	for _, name := range names {
		i := slices.IndexFunc(fields, func(f output.Field[T]) bool { return f.Name == name })
		f := fields[i]
		f.Table = true
		shown = append(shown, f)
	}
	for _, f := range fields {
		if !slices.Contains(names, f.Name) {
			rest = append(rest, f)
		}
	}
	return append(shown, rest...)
}

// fieldsOf turns fields of T into fields of U, from the T that get returns.
func fieldsOf[T, U any](fields []output.Field[T], get func(U) T) []output.Field[U] {
	out := make([]output.Field[U], len(fields))
	for i, f := range fields {
		out[i] = output.Field[U]{Name: f.Name, Table: f.Table, Spare: f.Spare, Get: func(u U) any { return f.Get(get(u)) }}
	}
	return out
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// baseClient returns the base repository and a client for it. named is the
// repository an argument's URL names, or zero to resolve it from -R, git
// config and remotes.
func (a *app) baseClient(ctx context.Context, named repo.Repo) (repo.Repo, *github.Client, error) {
	base := named
	if base == (repo.Repo{}) {
		var err error
		if base, err = repo.Base(ctx, a.repo); err != nil {
			return repo.Repo{}, nil, err
		}
	}
	c, err := a.client(ctx, base)
	return base, c, err
}
