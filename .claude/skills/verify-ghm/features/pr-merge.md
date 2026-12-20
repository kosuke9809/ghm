# Merge a pull request

`ghm pr merge` merges a PR, and with it every open PR below it in its GitHub stack. It is irreversible: without a terminal it needs `--yes`, and at a terminal it names the PRs and asks.

## Sub-features

- `merge-dryrun` prints the base, every PR that would merge, and each request and git command, and changes nothing.
- `merge-consent` exits 2 without `--yes` or without a method when there is no terminal. At a terminal it asks for both.
- `merge-one` merges a PR that is not in a stack, at the head commit that ghm saw.
- `merge-stack` merges a PR and those below it through the asynchronous API, all or none.
- `merge-again` exits 0 with `"already_merged":true` and writes nothing.
- `merge-stops` exits 8, 9 or 10 for what is in the way, and names the PR of the stack that it is about.
- `merge-race` merges nothing when someone pushes between the question and the answer.
- `merge-delete` deletes the branch on GitHub and here, and leaves one that something still needs, with a warning.
- `merge-auto` enables auto-merge, or adds to the merge queue.

## How to get to it (user POV)

- `ghm pr merge [<number> | <url> | <branch>] --merge | --squash | --rebase`
- `--delete-branch`, `--auto`, `--subject`, `--body`
- `--yes`, `--dry-run`, `--json`, `--jq`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes.
- **Never merge into `main`, and never merge a PR you did not open.** Get the user's consent, then push a throwaway base branch `proto/<you>-base` without `.github/workflows`, and open the PRs against that: one plain, one draft, one that conflicts with the base, and two on top of each other. Register those two with `gh stack link --base proto/<you>-base <lower> <upper>`.
- Before each real run, do the same with `--dry-run --json` and check that `.summary.base` is your branch and that `.summary.pull_requests` are yours.

- **Dry-run.** Run `run merge-dryrun -- pr merge <upper> --squash --dry-run --json`. You get exit `0`. `.summary.pull_requests` has the lower PR and then the upper one, `.operations[0].path` ends in `/pulls/<upper>/merge-async`, and its `body.sha` is the head of the upper one. The local log doesn't change.
- **Consent.** Run `run merge-noyes -- pr merge <plain> --squash --json` and `run merge-nomethod -- pr merge <plain> --yes --json`. You get exit `2` with the kinds `confirmation_required` and `usage`.
- **Draft and conflict.** Run `run merge-draft -- pr merge <draft> --merge --yes --json`, and the same for the conflict. You get exit `9` with the kinds `draft` and `conflict`.
- **One.** Run `run merge-one -- pr merge <plain> --squash --delete-branch --yes --json`. You get exit `0`, `"state":"merged"` and the `sha` of a commit on your base. The local log gains one line for both requests, with target `#<plain>` and status 200. `git ls-remote origin <branch>` prints nothing.
- **Again.** Run the same command again. You get exit `0` and `"already_merged":true`, and the local log doesn't change.
- **Stack.** Run `run merge-stack -- pr merge <upper> --squash --yes --json`. You get exit `0`, both PRs in `pull_requests`, and one line in the local log with target `#<lower> #<upper>` and status 202.
- **The question.** Run `run merge-ask --tty -- pr merge <n> --squash`. stderr names the PRs and the base and ends in `Continue? [y/N]`, then `cancelled`, with exit `2`.
- **Race.** Run the binary itself at a pseudo-terminal, push to the PR while the question is open, then answer `y`. You get exit `9` with kind `head_moved`. A push to the lower PR of a stack gives kind `merge_failed` and GitHub's message that the stack needs to be rebased.

Reads are enough for what this repo has no settings for. Find PRs with `gh pr list -R cli/cli --json number,mergeStateStatus,reviewDecision`, and only ever pass `--dry-run`.

- **Blocked.** Run `run merge-blocked -- pr merge <n> -R cli/cli --squash --dry-run --json` on a `BLOCKED` one. You get exit `9` with kind `blocked`, or `8` or `10` when a required check failed or has not finished.
- **Queue.** Run `run merge-queue -- pr merge <n> -R microsoft/vscode --dry-run --json`. You get exit `0`, `"state":"queued"` and the mutation `enablePullRequestAutoMerge`, without a method.

Afterwards, close the PRs that are left, unstack them with `gh stack unstack <number>`, and delete your branches.

## Gotchas

- GitHub rebases and retargets the PRs above the ones that merged. The local copies of their branches are then out of date, so `--delete-branch` later leaves them, with a warning.
- A PR that is not in line with the one below it still shows `CLEAN`. Only the merge finds out, after 202.
- GitHub shows a PR as `UNKNOWN` just after a push. ghm asks again for up to 4 seconds.
- Auto-merge and the merge queue can't be proved beyond the dry run here, since the repository has neither.
- A failed check that is not required does not stop the merge, as with gh. The warning is in `warnings`.
