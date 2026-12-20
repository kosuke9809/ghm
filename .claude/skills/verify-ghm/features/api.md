# API

`ghm api` calls any REST endpoint, or `graphql`, with gh's flags. A plain GET only reads, so it runs without asking. Any other call requires `--yes`. The credential is sent only to GitHub's API hosts.

## Sub-features

- `api-get` reads an endpoint, with `{owner}/{repo}` placeholders and `--jq`.
- `api-graphql` runs a query.
- `api-write-gate` stops a call that has a method, a field or `--input` and no `--yes`. It exits 2.
- `api-dryrun` prints the planned request and sends nothing.
- `api-host-guard` refuses another host, and a user-supplied `Authorization` header, with exit 2 before anything is sent.

## How to get to it (user POV)

- `ghm api <endpoint> [-X METHOD] [-f k=v] [-F k=v] [-H h:v] [--paginate] [--input file] [--jq expr]`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes.

- **GET.** Run `run api-get -- api 'repos/{owner}/{repo}' --jq .full_name`. You get exit `0`, and stdout is `kosuke9809/ghm`.
- **GraphQL.** Run `run api-graphql -- api graphql -f 'query=query{viewer{login}}' --jq .data.viewer.login`. This sends a POST because of the field. It's a read, but ghm still requires `--yes`, so you get exit `2` until you add `--yes`. With `--yes` you get exit `0`, the login, and one line in the local log.
- **Write gate.** Run `run api-write-gate -- api -X POST 'repos/{owner}/{repo}/issues' -f title=verify`. You get exit `2`, and stderr says that the command cannot be undone and the hint says to pass `--yes` (kind `confirmation_required`). Afterward, `gh issue list --search verify --state all` shows no new issue, and the local log doesn't change.
- **Dry-run.** Run `run api-dryrun -- api -X POST 'repos/{owner}/{repo}/issues' -f title=verify --dry-run`. You get exit `0`, stdout shows the planned POST, and the local log doesn't change.
- **Host guard.** Run `run api-host -- api https://example.com/x` and `run api-auth -- api user -H 'Authorization: token x'`. Both give exit `2` and send nothing.

## Gotchas

- `-X GET` written out explicitly counts as a flagged call, so it requires `--yes`. Only a GET with no flags runs without asking.
- `ghm api` has no `--json`, just like gh's `api`. Passing it exits 2 as an unknown flag.
- Never add `--yes` to a write other than graphql reads without the user's consent. The write really happens.
