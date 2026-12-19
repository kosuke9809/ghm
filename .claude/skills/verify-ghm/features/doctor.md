# Doctor

`ghm doctor` checks five things: git, the base repository, the credential helpers, whether git returns a credential, and whether the GitHub API is reachable. Its exit code names the first thing that failed.

## Sub-features

- `doctor-ok` shows all checks `true` and exits 0.
- `doctor-json` gives an array of `{check, ok, detail}`.
- `doctor-outside-repo` exits 2 with kind `not_git_repository` when the command runs outside a git repository.

## How to get to it (user POV)

- `ghm doctor`
- `ghm doctor --json`

## Driving it with ghm-verify

Preconditions:

- A run has been started.

- **Text.** Run `run doctor-text --tty -- doctor`. You get exit `0` and a `CHECK OK DETAIL` table in which every row is `true`.
- **JSON.** Run `run doctor-json -- doctor --json`. You get exit `0`, and stdout is an array of five objects in which every `ok` is `true`.
- **Outside a repo.** `run` always works in the clone, so run the binary directly: `(cd /tmp && <run>/bin/ghm doctor --json; echo $?)`. You get exit `2`, and stderr has `"kind":"not_git_repository"`.

## Gotchas

- The rate limit and reset time in `api.detail` change from run to run. Don't assert exact values.
- If `credential` is `false` here but `git fetch` works in the real checkout, git or gh config didn't reach the run. See Doctor in SKILL.md.
