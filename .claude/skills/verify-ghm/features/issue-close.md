# Close and reopen an issue

`ghm issue close` and `ghm issue reopen` change the state of an issue, then post `--comment`, and print the issue's URL.

## Driving it with ghm-verify

Preconditions: the doctor check passes, and you may write to a throwaway repository `<repo>` with an open issue `<n>`. Never use a real issue.

- **Dry-run.** Run `run issue-close-dryrun -- issue close <n> -R <repo> --comment x --dry-run --json`. You get exit `0`, a PATCH and then a POST of the comment. The local log doesn't change.
- **Close.** Run `issue close <n> -R <repo> --reason "not planned" --comment bye --json`. You get `state` `CLOSED` and `stateReason` `NOT_PLANNED`. `gh api repos/<repo>/issues/<n>` agrees and counts one comment.
- **Close again.** Run it with `--comment late` and no reason. You get exit `0`, stderr says the issue is closed already, and there are two comments. `gh issue close` drops the comment here.
- **Reopen.** `issue reopen <n> -R <repo> --comment back` opens it and adds a comment.
