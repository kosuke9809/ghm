# Edit an issue

`ghm issue edit` changes the title, body or labels of an issue and prints its URL. With `--expect-body-file` it stops when someone else changed the body.

## Driving it with ghm-verify

Preconditions: the doctor check passes, and you may write to a throwaway repository `<repo>` with an issue `<n>`. Never use a real issue.

- **Dry-run.** Run `run issue-edit-dryrun -- issue edit <n> -R <repo> --title x --add-label bug --dry-run --json`. You get exit `0` and only the requests whose result the issue lacks: a PATCH for the title and a POST for the label. The local log doesn't change.
- **Expected body.** Save the body with `issue view <n> --json body --jq .body > old.md`, and write `new.md` from it. `issue edit <n> --body-file new.md --expect-body-file old.md` exits `0`, and does so again when you repeat it. Change the body on GitHub to something else and repeat it: you get exit `9` with kind `body_changed`, and the body on GitHub stays.
- **Overwritten.** Start `gh api -X PATCH repos/<repo>/issues/<n> -f body=theirs` together with the edit, on a new issue each time. When the last body is yours and theirs came in between, the exit code is `9` with kind `body_overwritten`. It is never `0`.
- **Unknown label.** `issue edit <n> --add-label tpyo --json` exits `5` with kind `label_not_found`, and `gh api repos/<repo>/labels/tpyo` stays a 404.

## Gotchas

- GitHub's REST API makes a new label of an unknown name.
- The first edit adds two entries to the edit history: the original and the edit.
