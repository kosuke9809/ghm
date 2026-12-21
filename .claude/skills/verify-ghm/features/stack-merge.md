# Merge a stack

`ghm stack merge` merges the open PRs of a GitHub stack, from the lowest up to the one you name, through the asynchronous API: all of them or none. A number names a PR, or else a stack, which then merges up to its top. It works from GitHub alone, with no local stack. It is irreversible: without a terminal it needs `--yes`, and at a terminal it names the PRs and asks.

## Sub-features

- `stack-merge-dryrun` prints the base, every PR that would merge, and the one request, and changes nothing.
- `stack-merge-target` takes a PR number, `#number`, URL or branch, and a stack number, which merges the whole stack.
- `stack-merge-consent` exits 2 without `--yes`, without a method, with an unknown `--merge-method`, or without an argument, when there is no terminal. At a terminal it asks for the method and then for consent.
- `stack-merge-merge` merges the PRs up to the one named and leaves the PRs above open, retargeted to the base.
- `stack-merge-again` exits 0 with `"already_merged":true` and writes nothing.
- `stack-merge-missing` exits 5 with kind `not_in_stack` for a PR in no stack, and `not_found` for a number that is neither a PR nor a stack.
- `stack-merge-stops` exits 8, 9 or 10 for what is in the way, and names the PR of the stack that it is about.

## How to get to it (user POV)

- `ghm stack merge {<number> | <url> | <branch>} --merge | --squash | --rebase | --merge-method <method>`
- `-y/--yes`, `--dry-run`, `--json`, `--jq`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes.
- **Never merge into `main`, and never merge a PR you did not open.** Push a throwaway base branch `proto/<you>-base` without `.github/workflows`, and open PRs titled `proto:` against it: a stack of three (`<s1> <s2> <s3>`), a stack of two (`<s4> <s5>`), a draft with one PR on top, and one plain PR. Make each stack with `gh api -X POST -H 'X-GitHub-Api-Version: 2026-03-10' repos/kosuke9809/ghm/stacks --input - <<<'{"pull_requests":[<s1>,<s2>,<s3>]}'`, which prints the stack's number.
- Before each real run, do the same with `--dry-run --json` and check that `.summary.base` is your branch and that `.summary.pull_requests` are yours.

- **Dry-run.** Run `run sm-dryrun -- stack merge <s2> --squash --dry-run --json`. You get exit `0`. `.summary.pull_requests` is `<s1>` then `<s2>`, `.operations[0].path` ends in `/pulls/<s2>/merge-async`, and its `body.sha` is the head of `<s2>`. The local log doesn't change. The same with the stack's number names all three and ends in `/pulls/<s3>/merge-async`. The branch `proto/<you>-2` and the URL of `<s2>` give the same as `<s2>`.
- **Consent.** Run `run sm-noyes -- stack merge <s2> --squash --json`, `run sm-nomethod -- stack merge <s2> --yes --json`, `run sm-badmethod -- stack merge <s2> --merge-method fast --yes --json` and `run sm-noarg -- stack merge --squash --yes --json`. Each exits `2`, with the kinds `confirmation_required`, `usage`, `usage` and `usage`.
- **The question.** Run `run sm-ask --tty -- stack merge <s2> --squash`. stderr names `<s1>` and `<s2>` and the base, and ends in `Continue? [y/N] cancelled`, with exit `2`. Without a method, it first asks `How should pull request #<n> merge?`.
- **Missing.** Run `run sm-notstack -- stack merge <plain> --squash --yes --json`. You get exit `5`, kind `not_in_stack`, and a hint to use `ghm pr merge`. An issue's number, such as `28`, gives exit `5` and kind `not_found`.
- **Draft.** Run `run sm-draft -- stack merge <top of the draft> --squash --yes --json`. You get exit `9`, kind `draft`, and the draft's number in the message. Both PRs stay open.
- **Merge.** Run `run sm-merge -- stack merge <s2> --squash --yes --json`. You get exit `0`, `"state":"merged"`, `<s1>` and `<s2>` in `pull_requests`, and the `sha` that `git ls-remote origin proto/<you>-base` then prints. The local log gains one line with target `#<s1> #<s2>` and status 202. `<s3>` stays open, now based on your base branch.
- **Again.** Run the same command again. You get exit `0` and `"already_merged":true`, and the local log doesn't change.
- **Stack number and branch.** Run `run sm-stacknum -- stack merge <number of the second stack> --rebase -y --json`, and `run sm-branch -- stack merge proto/<you>-3 --merge --yes`. Each exits `0` and merges what is left of its stack.

Afterwards, unstack a stack that still has open PRs with `ghm stack unstack <number> --yes`, close the PRs that are left, and delete your branches.

## Gotchas

- Stack numbers and PR numbers come from one sequence, so a number is one or the other. ghm asks for the PR first, and only a bare number can name a stack: the URL of a PR never does.
- Without an argument it stops with exit 2. gh stack merge takes the stack checked out here; `ghm stack merge` never takes the current branch's stack, though ghm keeps local stacks (`ghm stack init`).
- The merge queue can't be proved here, since the repository has none. `ghm pr merge` uses the same request and has the dry run for it.
- `--jq` does not filter the plan that `--dry-run --json` prints, as with every command. Read the plan with `jq` instead.
- GitHub rebases and retargets the PRs above the ones that merged. Fetch their branches before you go on.
