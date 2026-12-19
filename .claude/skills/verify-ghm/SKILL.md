---
name: verify-ghm
description: Drive a freshly built ghm CLI against real GitHub and capture proof (command, stdout, stderr, exit code, local log). Use after changing a ghm command, to prove it works the way a user or agent runs it, beyond `make check`.
---

# Verify ghm

ghm is a short-lived CLI, so there's no server to keep running. You build the binary once per run, then run each command through `scripts/ghm-verify`. Each command runs in a scratch clone of this checkout. ghm's config and its local log go to directories that belong to the run. The command runs against real GitHub, with the credential that git already has.

Paths are relative to the repo root. `S=.claude/skills/verify-ghm/scripts/ghm-verify`.

## Rules that protect the user

- **Writes are real.** Only `--dry-run` stops a write. Commands in the remote-write category, such as `pr create`, send the write without asking even when no TTY is attached, because only irreversible commands require `--yes`. If you leave out `--dry-run`, the write happens. Before you run a write without `--dry-run`, get the user's consent for that specific write.
- **`--dry-run` still reads GitHub.** It reads the repository, the existing PR and the branches. It doesn't send a write and it doesn't add a line to the local log. Check this from the output of `run` (see Evidence).
- **Don't use `--web`.** It opens the user's browser.
- **Runs don't share state.** Each run has its own directory, so runs can happen side by side. Never point `GHM_VERIFY_RUN` at a run you didn't start.

## Launch

```sh
$S start
# GHM_VERIFY_RUN=20261219-204236-322229
# evidence: /tmp/ghm-verify/20261219-204236-322229/evidence
```

`start` builds `./cmd/ghm` with the version `verify-<sha>[-dirty]`. It clones this checkout to `<run>/repo` and checks out the same branch there. It points `origin` at the real GitHub URL and fetches. The shell doesn't keep variables between Bash calls, so put `GHM_VERIFY_RUN=<id>` at the front of every later command. The run is ready when `doctor` exits 0.

Uncommitted changes go into the binary (the version ends in `-dirty`), but they aren't in the clone. To exercise branch state, commit first.

## Doctor

```sh
GHM_VERIFY_RUN=<id> $S doctor
```

`doctor` checks three things: the binary reports the version that this run built, the clone's `origin` is a github.com URL, and `ghm doctor` passes all of its checks (git, base repository, credential helper, credential, API). If the credential check fails, git's credential config didn't reach ghm. The script links `$XDG_CONFIG_HOME/git` into the run and passes `GH_CONFIG_DIR` through. Look there first.

## Drive

```sh
GHM_VERIFY_RUN=<id> $S run <label> -- <ghm args...>
GHM_VERIFY_RUN=<id> $S run <label> --tty -- <ghm args...>   # under a pseudo-terminal
```

`run` executes `<run>/bin/ghm <args>` in the clone, with stdin closed. That means no TTY, which is how an agent runs ghm. Use `--tty` to see the human-facing output, such as tables, color and the y/N prompt. Under `--tty`, stdout goes to the pseudo-terminal and is saved to `stdout` with `\r\n` line endings, while stderr is saved on its own to `stderr`. The prompt gets no answer, so a command that waits for confirmation reads EOF and stops. `--tty` uses `script(1)` and works with both the util-linux version (Linux) and the BSD version (macOS).

A label may contain only letters, digits, `.`, `_` and `-`.

The feature recipes are in [features/README.md](features/README.md). If the map lists several entry points for a feature, prove each one.

## Evidence

Each `run` writes to `<run>/evidence/<label>/`:

- `command`: the ghm arguments, shell-quoted
- `stdout`, `stderr`, `exit`
- `state.before`, `state.after`: ghm's local log before and after the command

A proof covers four things:

- **The real user path.** Run the command the way a user or agent would. Don't call Go functions or use test fakes.
- **The action and the resulting state.** For a write, read the result back with a second ghm command, or with `gh`/`ghm api`.
- **Side effects.** A write adds exactly one line to the local log. A read or `--dry-run` adds none. `run` prints a diff of the local log whenever it changes.
- **Exit codes.** Compare the code with `ghm help exit-codes`. With `--json`, an error is a JSON object on stderr.

## Cleanup

```sh
GHM_VERIFY_RUN=<id> $S cleanup
```

This removes the binary, the clone and the config. It keeps `<run>/evidence` and `<run>/state`, because the local log is itself evidence. The run never starts a background process, so there's nothing to kill. Anything a real write created on GitHub, such as a PR, label or review request, isn't cleaned up by this. Undo it yourself and tell the user what you undid.

## Helpers

- `scripts/ghm-verify start | doctor | run <label> [--tty] -- <args> | cleanup`. The root directory defaults to `${TMPDIR:-/tmp}/ghm-verify` and can be changed with `GHM_VERIFY_ROOT`.
