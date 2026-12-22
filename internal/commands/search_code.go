package commands

import (
	"slices"
	"strings"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/output"
)

var codeFilters = []searchFlag{
	{name: "language", key: "language", usage: "Filter by language"},
	{name: "match", key: "in", usage: "Search only file contents or paths: {file|path}", repeat: matchAny, allowed: []string{"file", "path"}},
	ownerFlag,
	repoFlag,
	{name: "size", key: "size", usage: "Filter by file size, in `kilobytes`, such as \">10\""},
}

// fileFilters have no counterpart on github.com/search, which --web opens.
var fileFilters = []searchFlag{
	{name: "extension", key: "extension", usage: "Filter by file extension"},
	{name: "filename", key: "filename", usage: "Filter by filename"},
}

type codeRepository struct {
	ID            string `json:"id"`
	IsFork        bool   `json:"isFork"`
	IsPrivate     bool   `json:"isPrivate"`
	NameWithOwner string `json:"nameWithOwner"`
	URL           string `json:"url"`
}

type textMatch struct {
	Fragment string     `json:"fragment"`
	Matches  []codeSpan `json:"matches"`
	Property string     `json:"property"`
	Type     string     `json:"type"`
}

type codeSpan struct {
	Indices []int  `json:"indices"`
	Text    string `json:"text"`
}

func textMatches(r *github.CodeResult) []textMatch {
	matches := []textMatch{}
	for _, m := range r.TextMatches {
		spans := []codeSpan{}
		for _, hit := range m.Matches {
			spans = append(spans, codeSpan{hit.Indices, hit.GetText()})
		}
		matches = append(matches, textMatch{m.GetFragment(), spans, m.GetProperty(), m.GetObjectType()})
	}
	return matches
}

var searchCodeFields = []output.Field[*github.CodeResult]{
	{Name: "path", Get: func(r *github.CodeResult) any { return r.GetPath() }},
	{Name: "repository", Get: func(r *github.CodeResult) any {
		repo := r.GetRepository()
		return codeRepository{repo.GetNodeID(), repo.GetFork(), repo.GetPrivate(), repo.GetFullName(), repo.GetHTMLURL()}
	}},
	{Name: "sha", Get: func(r *github.CodeResult) any { return r.GetSHA() }},
	{Name: "textMatches", Get: func(r *github.CodeResult) any { return textMatches(r) }},
	{Name: "url", Get: func(r *github.CodeResult) any { return r.GetHTMLURL() }},
}

// codeLine is a row of the table: a line that matched, or a file without one.
type codeLine struct{ repository, path, match string }

var codeLineColumns = []output.Field[codeLine]{
	{Name: "repository", Get: func(l codeLine) any { return l.repository }, Table: true},
	{Name: "path", Get: func(l codeLine) any { return l.path }, Table: true},
	{Name: "match", Get: func(l codeLine) any { return l.match }, Table: true},
}

func codeLines(results []*github.CodeResult) []codeLine {
	var rows []codeLine
	for _, r := range results {
		row := codeLine{repository: r.GetRepository().GetFullName(), path: r.GetPath()}
		matched := false
		for _, m := range textMatches(r) {
			for line := range strings.Lines(m.Fragment) {
				if slices.ContainsFunc(m.Matches, func(s codeSpan) bool { return strings.Contains(line, s.Text) }) {
					row.match, matched = strings.TrimSpace(line), true
					rows = append(rows, row)
				}
			}
		}
		if !matched {
			rows = append(rows, row)
		}
	}
	return rows
}

func newSearchCode(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "code <query>...",
		Short: "Search code across GitHub",
		Long: "Search the code on GitHub's default branches by keywords, qualifiers and flags, and print each line that matched.\n\n" +
			"GitHub's API searches with an older engine than github.com, so the results can differ from the website's, " +
			"and it has no regular expressions.\n\n" +
			"An argument with spaces is one phrase. Put -- before an argument that starts with a hyphen.",
		Example: "  ghm search code panic --repo owner/repo\n" +
			"  ghm search code \"error handling\" --owner my-org --language go\n" +
			"  ghm search code lint --filename package.json\n" +
			"  ghm search code deque --extension py --json path,repository,url",
		Args:        cobra.ArbitraryArgs,
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	out := output.BindList(cmd, searchCodeFields)
	s := bindSearch(cmd, slices.Concat(codeFilters, fileFilters), nil)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		if s.web {
			s.filters = codeFilters
		}
		q, err := s.query(cmd, args)
		if err != nil {
			return err
		}
		if s.web {
			filename, _ := cmd.Flags().GetString("filename")
			extension, _ := cmd.Flags().GetString("extension")
			if extension != "" {
				filename += "." + strings.TrimPrefix(extension, ".")
			}
			if filename != "" {
				q.add(searchTerm("path", filename))
			}
			return a.browse(ctx, s.url(q, "code"))
		}
		c, err := a.anyClient(ctx)
		if err != nil {
			return err
		}
		code, err := fetchFound(s.limit, func(page github.ListOptions) (found[*github.CodeResult], *github.Response, error) {
			r, resp, err := c.Search.Code(ctx, q.plain(), &github.SearchOptions{TextMatch: true, ListOptions: page})
			if err != nil {
				return found[*github.CodeResult]{}, resp, err
			}
			return found[*github.CodeResult]{r.CodeResults, r.GetTotal(), r.GetIncompleteResults()}, resp, nil
		})
		if err != nil {
			return err
		}
		code.report(a.io, s.limit, "files")
		if out.JSON() {
			return out.Print(a.io, code.items)
		}
		return output.Table(a.io, codeLineColumns, codeLines(code.items), "No files match this search")
	}
	return cmd
}
