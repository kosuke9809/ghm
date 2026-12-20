# Status

`ghm status` shows what concerns the user across repositories, in the sections of `gh status`: assigned issues, assigned PRs, review requests, mentions, and repository activity. Unlike gh, it has `--json`.

## Sub-features

- `status-text` prints the five sections in gh's order, each with its first 5 items, or 10 for the activity, and how many more there are.
- `status-json` prints one object with every item, and `warnings`.
- `status-narrow` limits every section with `--org` and `--exclude`.
- `status-outside` works in a directory that is in no git repository.
- `status-usage` exits 2 for `--repo`, and for an `--exclude` that isn't `owner/name`.
- `status-notifications` exits 4 with kind `missing_scope` when the credential can't read notifications.
- `status-partial` exits 0 with a warning when an organization's SSO hides some items.

## How to get to it (user POV)

- `ghm status [--org login] [--exclude owner/name,...]`
- `--json`, `--jq`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes. The credential has the `notifications` or `repo` scope. `gh api -i notifications | grep -i x-oauth-scopes` shows its scopes.

- **JSON.** Run `run status-json -- status --json`. You get exit `0` and an object with `assignedIssues`, `assignedPullRequests`, `reviewRequests`, `mentions`, `repositoryActivity` and `warnings`.
- **The same items as gh.** Run `gh status` right after. The `owner/repo#number` that it shows are the first 5 items of each section in the JSON, and the first 10 of `repositoryActivity`.
- **Text.** Run `run status-tty --tty -- status`. You get the five titles, each with a table or `Nothing here`.
- **Narrow.** Run `run status-org -- status --org cli --json`. Every item is in `cli`. Pick a repository from the activity, run `run status-exclude -- status --exclude <it> --json`, and it is gone.
- **Outside git.** In an empty directory that is in no git repository, run `<run>/bin/ghm status --json`. You get exit `0`.
- **Usage.** Run `run status-repo -- status -R cli/cli --json` and `run status-bad -- status --exclude cli --json`. Both exit `2`, and nothing is sent.

`status-notifications` needs a fine-grained token, and `status-partial` an organization with SSO. Only the tests cover them so far.

## Gotchas

- The output names private repositories. Don't paste it anywhere public. Compare counts instead.
- An empty section proves little. An account with nothing assigned or mentioned gets `[]` from a broken section too.
- PRs in the activity have an empty `title`, because GitHub's events don't carry it. gh shows them empty too.
- gh reads only the first 50 notifications, and ghm the first 300, so ghm can list more mentions.
- A mention is listed only while the latest comment of its thread is the one that mentions the user, as in gh.
