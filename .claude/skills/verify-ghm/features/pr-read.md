# Read pull requests

`ghm pr list` and `ghm pr view` read PRs in the base repository. With `--json`, they print the fields you ask for, the way gh does.

## Sub-features

- `pr-list-state` filters with `--state {open|closed|merged|all}` and `-L`.
- `pr-view-number` shows one PR by number, URL or branch.
- `pr-json-fields` prints only the requested `--json` fields, and `--jq` filters them.
- `pr-view-missing` exits 5 for a PR that doesn't exist.

## How to get to it (user POV)

- `ghm pr list [--state ...] [--author @me] [--json fields]`
- `ghm pr view [<number> | <url> | <branch>] [--json fields]`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes. PRs #1 through #9 are merged.

- **List merged.** Run `run pr-list-merged -- pr list --state merged -L 3 --json number,state`. You get exit `0` and three objects with `"state":"MERGED"`, highest number first.
- **View by number.** Run `run pr-view-number -- pr view 8 --json number,title,state`. You get exit `0` and one object whose `number` is `8`, `state` is `"MERGED"` and `title` is `"feat(pr): add pr create with dry-run, confirmation, config and audit log"`. Key order isn't fixed.
- **jq.** Run `run pr-view-jq -- pr view 8 --json title --jq .title`. stdout is the title alone.
- **Missing.** Run `run pr-view-missing -- pr view 99999 --json number`. You get exit `5`, and stderr has a JSON error with code 5.
- **Human output.** Run `run pr-list-tty --tty -- pr list --state merged -L 3`. You get a table, not JSON.

## Gotchas

- The default `--state` is `open`. A bare `pr list` prints only the PRs that are open at that moment, and when there are none it prints nothing and still exits 0. Don't assert a fixed list of open PRs.
- A field name that doesn't exist exits 2 and lists the valid fields.
