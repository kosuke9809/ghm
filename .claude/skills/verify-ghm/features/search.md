# Search

`ghm search prs`, `ghm search issues` and `ghm search code` search all of GitHub by keywords, qualifiers and gh's filter flags. They print a table or, with `--json`, the fields gh prints.

## Sub-features

- `search-prs` and `search-issues` filter with the flags of `gh search prs` and `gh search issues`.
- `search-mixed` adds a `KIND` column to the table when `--include-prs` lets both in.
- `search-code` prints each line that matched, and the file alone when only qualifiers matched.
- `search-outside` works in a directory that is in no git repository.
- `search-quoting` keeps a flag's value in one term, whatever spaces, quotes or line breaks it has.
- `search-limit` exits 2 for a `--limit` over 1000, and warns on stderr when more than 1000 results match `--limit 1000`.
- `search-rate` exits 6 with the limit of search itself, which is lower than the one `doctor` shows.

## How to get to it (user POV)

- `ghm search prs [<query>...] [--repo owner/repo] [--owner login] [--state open] [--author @me] ...`
- `ghm search issues [<query>...] [--include-prs] [--search-type semantic] ...`
- `ghm search code <query>... [--filename name] [--extension ext] [--language lang] ...`
- `--json`, `--jq`, `--limit`, `--web` on each

## Driving it with ghm-verify

Preconditions:

- The doctor check passes. `gh api rate_limit --jq .resources.search.remaining` shows at least 10.

- **The same results as gh.** Run `run search-prs -- search prs --repo cli/cli --sort created --order asc --limit 130 --json number,title,state`. You get exit `0` and the 130 objects that `gh search prs` prints for the same arguments. The old PRs don't change, so this compares two pages.
- **Both kinds.** Run `run search-mixed -- search issues --include-prs --repo cli/go-gh --limit 5`. The first column is `KIND`, with `pr` or `issue`.
- **Code.** Run `run search-code -- search code errWithExitCode --repo cli/cli`. Each row has a line with `errWithExitCode`.
- **Quoting.** Run `run search-quoting -- search prs --repo cli/cli --label 'nosuch is:open' --json number`. You get exit `0` and `[]`. Without the quotes that ghm adds, `is:open` would be a term of its own.
- **Outside git.** In an empty directory that is in no git repository, run `<run>/bin/ghm search prs --repo cli/cli --limit 1`. You get exit `0`.
- **Over the limit.** Run `run search-limit -- search prs fix --limit 1001 --json`. You get exit `2`, and nothing is sent.
- **More than GitHub returns.** Run `run search-capped -- search issues crash --limit 1000 --json number --jq length`. You get exit `0`, about `1000` (GitHub returned 997 once), and a warning on stderr. It uses 10 of the 30 requests a minute.
- **Rate limit.** Run the last one until it fails. You get exit `6`, kind `rate_limited`, `"limit":30` and the time of the reset.

## Gotchas

- gh and ghm share the rate limit: 30 requests a minute for issues and PRs, 10 for code. Space out comparisons.
- `closedAt` of something open is `0001-01-01T00:00:00Z`, as in `gh search`. `pr list` and `issue list` print `null`.
- An argument with a colon is search syntax even when it has spaces, as in gh: `"crash is:open"` is a keyword and a qualifier.
- GitHub rejects parentheses in a value, quoted or not. You get exit `2` and "invalid syntax".
- gh rewrites text that spells out a control character, such as `\u001b`, in `--json`. ghm prints it as the author wrote it.
- Results can come from private repositories that the credential can read. Use `--repo` with a public one in anything you share.
