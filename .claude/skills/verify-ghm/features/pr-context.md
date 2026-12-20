# Pull request context

`ghm pr context` prints what it takes to fix a PR in one bounded result: the description, the changed files, the files that conflict, the unresolved review threads, and why the checks failed. `truncated` names each part that is not whole, with the command that gives all of it.

## Sub-features

- `context-fail` shows one excerpt for matrix jobs that failed in the same way, with every job's name, state and `details_url`.
- `context-fail-apart` keeps jobs that failed differently apart.
- `context-clean` has no failures and no conflicts, and `truncated` has only `diff`.
- `context-conflict-unknown` has `"conflicts":null` and a `git` command in `truncated` when the local repository lacks a commit.
- `context-conflict` lists the conflicting files once the repository has both commits, and leaves the repository as it was.
- `context-diff` puts the diff in `diff` with `--diff`, and drops `diff` from `truncated` when it is whole.
- `context-log-lines` limits each excerpt to `--log-lines`.

## How to get to it (user POV)

- `ghm pr context [<number> | <url> | <branch>]`
- `--diff`, `--log-lines`, `--json`, `--jq`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes. PRs #15 (conflict), #16 and #18 (failed jobs) and #25 (no CI) are closed without merging. GitHub deletes logs after 90 days. From 2027-03-19 on, the recipes for #16 and #18 need a new failing PR.

- **Same failure twice.** Run `run context-fail -- pr context 16 --json --jq '.mergeable_state, (.failures[] | [.checks[].name], (.log | split("\n") | length)), [.truncated[].part]'`. You get exit `0`, `unstable`, one list with `check (ubuntu-latest)` and `check (macos-latest)`, `24`, and `["diff","failures"]`.
- **Two failures.** Run `run context-fail-apart -- pr context 18 --json --jq '.failures | length'`. You get exit `0` and `2`.
- **Clean.** Run `run context-clean -- pr context 25 --json mergeable_state,conflicts,comments,failures,truncated`. You get exit `0`, `clean`, three empty lists, and one entry in `truncated`, for `diff`.
- **Conflict, commits not here.** Run `run context-conflict-unknown -- pr context 15 --json conflicts,truncated`. You get exit `0`, `"conflicts":null`, and a `truncated` entry for `conflicts` whose command starts with `git fetch https://github.com/kosuke9809/ghm`.
- **Conflict, commits here.** In the run's clone, run the command from the step before. It exits `1` and prints `proto/c.txt` after a tree ID. Then run `run context-conflict -- pr context 15 --json conflicts,truncated`. You get exit `0`, `"conflicts":["proto/c.txt"]`, and no `conflicts` in `truncated`.
- **Diff.** Run `run context-diff -- pr context 15 --diff --json --jq '.diff, [.truncated[].part]'`. You get exit `0` and a diff that starts with `diff --git a/proto/c.txt b/proto/c.txt`. `diff` is not in `truncated`.
- **Log limit.** Run `run context-log-lines -- pr context 16 --log-lines 5 --json --jq '.failures[].log | split("\n") | length'`. You get exit `0` and `5`.
- **For a person.** Run `run context-text --tty -- pr context 16`. You get exit `0`, the fields as `name:` lines, and two `failed:` lines above one excerpt.

## Gotchas

- `context-conflict-unknown` needs a clone without the two commits. A run's first `pr context 15` has that. After the `git fetch`, it doesn't.
- The conflicts are with the base branch's current tip. #15's base branch is deleted, so ghm uses the commit that GitHub recorded, and the result doesn't change.
- For a moment after a push, GitHub's two APIs name different head commits. `mergeable_state` is then `unknown`, even when GitHub shows a state for the older commit.
