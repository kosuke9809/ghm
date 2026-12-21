# Push, submit and unstack a stack

`ghm stack push` pushes every branch of the local stack with one `git push`, all at once, each with a lease on what the clone last saw of it. `ghm stack submit` does the same and then makes the missing PRs, each based on the branch below, and the stack of them on GitHub, or adds the new ones on top of it. `ghm stack unstack` takes the stack apart on GitHub and forgets the local one. Push and submit write at once. Unstack cannot be undone, so it asks first.

## Sub-features

- `stack-push` pushes the branches that are not merged or in the merge queue, with `--atomic` and `--force-with-lease=refs/heads/<b>:<refs/remotes/<remote>/<b>>`, to `--remote`, else where git pushes the branch, else the remote of the base repository. When GitHub has a commit that the clone has not fetched, nothing is pushed and it exits 9 `push_failed`. `--no-atomic` pushes the branches one by one.
- `stack-submit` pushes, then makes a draft PR for each branch without one (`--open` makes them ready, and marks drafts ready). The title and body come from the branch's only commit, else the title is the branch name in words. The repository's PR template replaces the body. A PR based on the wrong branch is moved while the stack is not on GitHub yet. It makes the stack, adds new PRs on top, or takes the stack that has the PRs already. It records the PR numbers and the stack number in `stacks.json`.
- `stack-diverged`: when GitHub's stack has PRs that the local one lacks, submit exits 9 `stack_diverged` and writes no stack.
- `stack-unstack` takes the current branch's stack, or a stack number (`7` or `#7`). It exits 2 without `--yes` and no terminal. `--local` only forgets the local stack. A stack gone from GitHub is forgotten with a warning; one never tracked exits 5 `not_found`. GitHub refusing every PR exits 9 `unstack_refused`.
- `--dry-run` prints the `git push`, the requests, and the stacks it would write, and does none of them.

## How to get to it (user POV)

- `ghm stack push [--remote <name>] [--no-atomic]`
- `ghm stack submit [--open] [--auto] [--remote <name>] [--no-atomic]`
- `ghm stack unstack [<stack-number>] [--local] [--yes]`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes. Run every command through `run`, in the scratch clone.
- Push a throwaway base `proto/<you>-base` (from `origin/main` without `.github/workflows`, so no CI runs), then `run init -- stack init --base proto/<you>-base proto/<you>-a`, a commit `proto: a`, `stack add proto/<you>-b`, and a commit `proto: b`. The PR titles come from those commits, so they start with `proto:`.

- **Push.** `stack push --dry-run` prints one `git push` with `--atomic`, two leases and two refspecs. `stack push --json` gives `"pushed":[a, b]`, `git ls-remote origin 'refs/heads/proto/<you>-*'` matches the local tips, and the local log gains one line.
- **Lease.** Push another commit to `proto/<you>-a` from elsewhere (`git push <url> <sha>:refs/heads/proto/<you>-a`), amend `-a` locally, and run `stack push`: exit `9` `push_failed`, git says `atomic push failed` and `stale info`, and GitHub keeps the other commit. After `git fetch`, it pushes.
- **Submit.** `stack submit --dry-run` plans the push, two `POST .../pulls` (draft, `-b` based on `-a`) and `POST .../stacks` with `<new pull request of ...>`. `stack submit --json` makes both PRs and the stack; read it back with `gh api -H 'X-GitHub-Api-Version: 2026-03-10' repos/kosuke9809/ghm/stacks/<n>`. The log line has status 201. Again, it prints `stack #<n> is up to date` and logs no status.
- **Grow.** `stack add proto/<you>-c`, commit `proto: c`, then `stack submit --open --json`: the third PR is created, GitHub's stack lists all three, and every PR is ready.
- **Take and diverge.** Delete `"number"` from `stacks.json`: submit takes stack `<n>` back. Delete the top branch from `stacks.json` instead: exit `9` `stack_diverged` naming both lists.
- **Unstack.** `stack unstack` exits `2`; `--dry-run` plans `POST .../stacks/<n>/unstack` and `none left`; `--tty` asks `Unstack stack #<n> on GitHub, and forget the local stack ...` and cancels with exit `2`; `--yes --json` gives `"remaining":[]`, and the stack is 404. After a new `stack init` of the same branches and a submit, `--local` leaves GitHub's stack, `unstack '#<n>' --yes` unstacks it, and the same again exits `5`.

Afterwards, close your PRs and delete your branches, the base too.

## Gotchas

- The lease is on the remote-tracking ref, and push never fetches first, unlike gh stack: run `git fetch` yourself when GitHub has commits you want to overwrite.
- A stack needs two PRs or more: a stack of one branch gets its PR and no stack.
- Unstacking a stack with merged or queued PRs keeps those on GitHub, in `remaining`. It can't be shown here without merging, so the unit tests cover it, and the retries after a 409.
- Closing the PRs leaves the stack on GitHub with `"open":false`. Unstack before you close them.
