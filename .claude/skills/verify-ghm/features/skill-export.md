# Export the Claude Code skill

`ghm skill export` prints a SKILL.md that teaches an agent to use ghm: rules for agents, the exit codes, how ghm differs from gh, and recipes. It names only the commands that this ghm has. stderr gets an example of Claude Code permission rules from the categories. It reads neither GitHub nor the repository.

## Sub-features

- `skill-export` prints the SKILL.md on stdout and the permission example on stderr.
- `skill-export-json` puts both on stdout as `skill` and `permissions`.

## How to get to it (user POV)

- `ghm skill export > ~/.claude/skills/ghm/SKILL.md`
- `ghm skill export --json [skill,permissions] [--jq expression]`

## Driving it with ghm-verify

Preconditions: the doctor check passes. No network is needed.

- **Skill.** Run `$S run skill-export -- skill export`. You get exit `0`. stdout starts with `---`, `name: ghm` and a `description:` line, and has the version that `start` built. stderr has a JSON object with `permissions.allow` and `permissions.ask`.
- **Only built commands.** Every `ghm ...` in backquotes in stdout is a command of this ghm. `stack submit` is not in it.
- **Permissions.** Run `$S run skill-export-json -- skill export --json permissions --jq .permissions.ask`. You get the rules of every remote-write and irreversible command, such as `Bash(ghm pr create *)` and `Bash(ghm api *)`. None of them is in `allow`.

## Gotchas

- Don't write the skill into the user's `~/.claude/skills/` during a check. Redirect it into the run's directory.
- The rules are only an example. A rule matches the command as Claude writes it; `ghm -R owner/repo pr create` matches no rule and gets the usual prompt.
