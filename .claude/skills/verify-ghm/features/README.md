# ghm verification map

This directory is the maintained source for verifying ghm's user-facing behavior. Read this index before you drive ghm, then use the matching feature file as the recipe.

## Baseline preconditions

- A run was started with `ghm-verify start`, and `GHM_VERIFY_RUN=<id> ghm-verify doctor` exits 0.
- The base repository is `kosuke9809/ghm`, resolved from the clone's `origin`.
- git's credential helper returns a github.com credential (`doctor` shows `credential true`).
- The repo has merged PRs #1 through #9. Their numbers are stable, and the read recipes use them.

## Driving conventions

- Run every command as `GHM_VERIFY_RUN=<id> ghm-verify run <label> -- <args>`. The label names the feature and the entry point, such as `pr-view-number`.
- Use `--json` with fields for stable assertions. Use `--tty` only to prove the human-facing output.
- Treat every command as literal. Don't change quoted values or flags.
- Run a write without `--dry-run` only with the user's consent, and undo it afterward.

## Proof and skip reporting

- A CLI proof is the evidence directory: command, stdout, stderr, exit code, and the local log before and after.
- A proof of a write is the read-back from a second command, plus exactly one new line in the local log.
- Every claim names its feature ID and its evidence label.
- If you can't reach a path, report the command you tried and the precondition that was missing. Don't report a path as verified because you verified a different one.

## Feature entry contract

Each feature file starts with an H1 title and a paragraph that describes the behavior. It then has four H2 sections, in this order: `Sub-features`, `How to get to it (user POV)`, `Driving it with ghm-verify`, and `Gotchas`.

## Features

- [Doctor](./doctor.md): the setup checks and the exit codes they lead to.
- [Help for agents](./agent-help.md): `agent-help`, `<command> --help --json` and `help config`.
- [Export the Claude Code skill](./skill-export.md): `skill export`, the SKILL.md, and the permission example.
- [Status](./status.md): `status` across repositories, its sections, and what notifications need.
- [Read pull requests](./pr-read.md): `pr list` and `pr view`, as text and as JSON.
- [Show a pull request's changes](./pr-diff.md): `pr diff` as a diff, patches or file names, its colors, and a diff GitHub refuses to make.
- [Open a pull request in the browser](./pr-open.md): `pr open`, with a stand-in for the browser.
- [Update a pull request branch](./pr-update-branch.md): `pr update-branch` by merge and `--rebase`, up to date, and conflicts.
- [Review a pull request](./pr-review.md): `pr review`, the commit it names, the stop on your own PR, and the prompts.
- [Mark a pull request ready](./pr-ready.md): `pr ready` and `--undo`, and the runs that change nothing.
- [Reply to and resolve review threads](./review-reply.md): `review reply` and `review resolve`, their dry runs, and what names a thread.
- [Pull request context](./pr-context.md): `pr context`, which gathers the failures, conflicts and unresolved threads of a PR up to a limit.
- [Check out a pull request](./pr-checkout.md): `pr checkout` for branches and forks, existing local branches, and what it refuses to overwrite.
- [Set the base repository](./repo.md): `repo set-default`, with a name, with an unknown name, and without a terminal.
- [Delete merged local branches](./branch-clean.md): `branch clean` after merge commits and squash merges, what it keeps and why, and how a branch comes back.
- [Create a pull request](./pr-create.md): the dry-run plan, the unpushed-branch stop, and returning the existing PR.
- [Take the base branch into a pull request locally](./pr-sync.md): `pr sync` by merge and rebase, stopping on a conflict and going on, the push, and what it refuses.
- [Merge a pull request](./pr-merge.md): `pr merge` of one PR and of a stack, its dry run, what stops it, and which branches it deletes.
- [Merge a stack](./stack-merge.md): `stack merge` up to a PR or of a whole stack by its number, its dry run, the question, and what it refuses.
- [Stacks of branches](./stack.md): `stack init`, `add`, `up`, `down`, `view` and `checkout`, the local store and its lock, and a stack taken from GitHub.
- [Push, submit and unstack a stack](./stack-submit.md): `stack push` with its lease, `stack submit` making the PRs and GitHub's stack, and `stack unstack`, with their dry runs and refusals.
- [Rebase and sync a stack](./stack.md#rebase-and-sync): `stack rebase` and `stack sync`, a conflict and going on, what the remote and GitHub's stack changed, merged branches, and unstacking.
- [Comment on an issue](./issue-comment.md): `issue comment` on an issue or PR, its dry run, and the missing-body stop.
- [Edit an issue](./issue-edit.md): `issue edit`, its dry run, `--expect-body-file` against other people's edits, and unknown labels.
- [Create an issue](./issue-create.md): `issue create`, its dry run, the second run that makes no second issue, and unknown labels.
- [Close and reopen an issue](./issue-close.md): `issue close` and `issue reopen`, their dry run, and the comment on an issue that is closed already.
- [CI status](./ci-status.md): `ci status` and its alias `pr checks`, with their exit codes.
- [CI logs](./ci-logs.md): `ci logs`, the part of a failed job's log that says why, and the signed URL that stays out of errors.
- [Run failed CI jobs again](./ci-rerun.md): `ci rerun` and `run rerun --failed`, with what they say when GitHub can't.
- [Watch CI checks](./ci-watch.md): `ci watch`, `pr checks --watch` and `run watch`, at a terminal and away from one.
- [GitHub Actions runs](./run.md): `run list` and `run view`, with gh's JSON names and the whole logs of failed jobs.
- [Wait for CI](./wait-ci.md): `wait ci` until the checks pass, fail, conflict or time out.
- [Wait for a review](./wait-review.md): `wait review` until a login, Copilot or everyone requested has reviewed.
- [Wait for anything to happen on a pull request](./wait-event.md): `wait event` until there is a comment, a review, a push, CI or a change of state.
- [Listen to the events of a pull request](./event-listen.md): `event listen`, which is `gh event listen`.
- [Wait for a mergeable pull request](./wait-mergeable.md): `wait mergeable` until a PR is clean, cannot become so, or time runs out.
- [Search](./search.md): `search prs`, `search issues` and `search code`, their quoting, and the limits of GitHub search.
- [Run a workflow](./workflow-run.md): `workflow run`, what names a workflow, its inputs, `--json` as input, and what GitHub refuses.
- [API](./api.md): `ghm api` reads, the write gate, and the host guard.
