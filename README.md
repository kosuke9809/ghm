# ghm

[![check](https://github.com/kosuke9809/ghm/actions/workflows/check.yml/badge.svg)](https://github.com/kosuke9809/ghm/actions/workflows/check.yml)
[![release](https://img.shields.io/github/v/release/kosuke9809/ghm)](https://github.com/kosuke9809/ghm/releases)
[![license](https://img.shields.io/github/license/kosuke9809/ghm)](LICENSE)

git の資格情報を使って GitHub の日常操作をする CLI。人もエージェント（Claude Code など）も、同じコマンドを使う。

- **資格情報を持たない。** git の資格情報ヘルパー（Git Credential Manager など）が返すものを使う。トークンは表示も保存もせず、GitHub の API ホスト以外には送らない。
- **エージェントが扱いやすい。** 出力は `--json` で機械が読める形になり、終了コードは意味ごとに分かれ、すべてのコマンドに区分（読む・書く・取り消せない）が付く。
- **`gh` に近い。** コマンドと挙動を `gh` と `gh stack` に合わせてある。違うところは `ghm agent-help` に書いてある。

## インストール

Linux と macOS（amd64・arm64）で動く。

```sh
curl -fsSL https://raw.githubusercontent.com/kosuke9809/ghm/main/install.sh | sh
ghm --version
```

- 最新の [Release](https://github.com/kosuke9809/ghm/releases) を `checksums.txt` と突き合わせてから、`~/.local/bin/ghm` に置く。
- 版は `| sh -s -- v0.2.0`、置き場所は `GHM_INSTALL_DIR=/usr/local/bin` で変える。`~/.local/bin` が PATH に無ければ知らせる。
- 手で入れるなら、Release からアーカイブと `checksums.txt` を取る。Go があれば `go install github.com/kosuke9809/ghm/cmd/ghm@latest` でもよい（この場合 `ghm --version` は `dev`）。
- 署名はまだない。チェックサムは、ダウンロードが壊れていないことだけを確かめる。

## はじめに

git が GitHub の資格情報を返せる状態にして、`ghm doctor` で確かめる。

```sh
ghm doctor                          # git・資格情報・API・基準リポジトリを調べる
ghm pr list --author @me            # 自分のPR
ghm pr create --dry-run             # 作るPRを、何も書かずに確かめる
ghm pr merge 123 --yes              # マージする（取り消せないので --yes が要る）
ghm wait ci 123                     # CI が終わるまで待つ
```

`ghm wait` は、`gh` 2.105 以降が入っていてログイン済みなら、変化の知らせを `gh event listen` で受け取り、数秒で気づく。無ければ10〜60秒おきに確かめる。どちらでも結果は同じ。

基準リポジトリは、カレントディレクトリの git から決まる。決められないときは `-R owner/repo` を付けるか、`ghm repo set-default owner/repo` で決める。

## コマンドの区分

どのコマンドにも区分が付いていて、表の右の列に出る。

| 区分 | 意味 |
| --- | --- |
| read | 読むだけ |
| local-write | 手元の git や設定を書く |
| remote-write | GitHub に書く。`--dry-run` を付けると、書かずに何をするかだけを出す（読み取りはする） |
| irreversible | 取り消せない。`--yes` が要る。端末が無く `--yes` も無ければ、終了コード 2（`confirmation_required`）で止まる |

終了コードは `ghm help exit-codes`、設定ファイルは `ghm help config` で見られる。

## エージェントから使う

- `ghm agent-help`: 全コマンドの用途・フラグ・出力の形・終了コード・区分・`gh` との違いを、1つの JSON で返す。1コマンド分は `ghm <command> --help --json`。
- `ghm skill export`: Claude Code 用の SKILL.md を出す。標準エラーには、区分から作った許可設定の例が出る。ghm を更新したら作り直す。

## コマンド

表はコマンドの定義から作る。コマンドを足したり説明を変えたりしたら、`make generate` で作り直す。

<!-- BEGIN commands -->
| Command | What it does | Category |
| --- | --- | --- |
| `ghm agent-help` | Describe every command in one JSON document, for agents | read |
| `ghm api` | Make an authenticated GitHub API request | irreversible; read without `--field`, `--input`, `--method`, `--raw-field` |
| `ghm branch clean` | Delete the local branches that are merged | irreversible |
| `ghm ci logs` | Show why the CI checks of a pull request failed | read |
| `ghm ci rerun` | Run the failed CI jobs of a pull request again | remote-write |
| `ghm ci status` | Show the CI checks of a pull request | read |
| `ghm ci watch` | Show the CI checks of a pull request until they have all finished | read |
| `ghm doctor` | Check git, the base repository, the credential and the GitHub API | read |
| `ghm event listen` | Print a pull request's events, through gh | read |
| `ghm issue close` | Close an issue | remote-write |
| `ghm issue comment` | Add a comment to an issue or pull request | remote-write |
| `ghm issue create` | Create an issue, or return your open one with the same text | remote-write |
| `ghm issue edit` | Change an issue's title, body or labels | remote-write |
| `ghm issue list` | List issues in the base repository | read; remote-write with `--interactive` |
| `ghm issue reopen` | Reopen a closed issue | remote-write |
| `ghm issue view` | Show an issue | read |
| `ghm pr checkout` | Check out a pull request in the local repository | local-write |
| `ghm pr checks` | Show the CI checks of a pull request | read |
| `ghm pr context` | Show all it takes to fix a pull request, in one bounded result | read |
| `ghm pr create` | Create a pull request, or return the open one for the branch | remote-write; read with `--web` |
| `ghm pr diff` | Show the changes in a pull request | read |
| `ghm pr list` | List pull requests in the base repository | read |
| `ghm pr merge` | Merge a pull request | irreversible |
| `ghm pr open` | Open a pull request in the browser | read |
| `ghm pr ready` | Mark a draft pull request as ready for review | remote-write |
| `ghm pr review` | Approve, request changes on, or comment on a pull request | remote-write |
| `ghm pr sync` | Take the base branch into the current branch's pull request, locally | local-write; remote-write with `--push` |
| `ghm pr update-branch` | Take the base branch into a pull request's branch, on GitHub | remote-write |
| `ghm pr view` | Show a pull request and whether it can merge | read |
| `ghm repo set-default` | Record the base repository for this git repository | local-write; read with `--view` |
| `ghm review comments` | List the unresolved review threads of a pull request | read |
| `ghm review reply` | Reply in a review thread | remote-write |
| `ghm review resolve` | Resolve a review thread | remote-write |
| `ghm run list` | List GitHub Actions runs, newest first | read |
| `ghm run rerun` | Run the failed jobs of a workflow run again | remote-write |
| `ghm run view` | Show a GitHub Actions run, its jobs and their logs | read |
| `ghm run watch` | Show the jobs of a GitHub Actions run until it has finished | read |
| `ghm search code` | Search code across GitHub | read |
| `ghm search issues` | Search issues across GitHub | read |
| `ghm search prs` | Search pull requests across GitHub | read |
| `ghm skill export` | Print a SKILL.md for Claude Code that teaches ghm | read |
| `ghm stack add` | Add a branch on top of the stack | local-write |
| `ghm stack checkout` | Check out a stack by stack number, pull request or branch | local-write |
| `ghm stack down` | Move down the stack, toward the trunk | local-write |
| `ghm stack init` | Start a stack of branches | local-write |
| `ghm stack merge` | Merge a stack up to a pull request | irreversible |
| `ghm stack push` | Push the branches of the stack | remote-write |
| `ghm stack rebase` | Rebase the stack's branches onto each other, without pushing | local-write |
| `ghm stack submit` | Push the stack and make its pull requests and GitHub stack | remote-write |
| `ghm stack sync` | Take the trunk's changes into the stack, and push every branch | remote-write |
| `ghm stack unstack` | Unstack a stack on GitHub and forget it here | irreversible; local-write with `--local` |
| `ghm stack up` | Move up the stack, away from the trunk | local-write |
| `ghm stack view` | Show the stack and the state of its pull requests | read |
| `ghm status` | Show the issues, pull requests and mentions that concern you | read |
| `ghm wait ci` | Wait for the CI checks of a pull request to finish | read |
| `ghm wait event` | Wait for anything to happen on a pull request | read |
| `ghm wait mergeable` | Wait for a pull request to become mergeable | read |
| `ghm wait review` | Wait for someone to review a pull request | read |
| `ghm workflow run` | Run a workflow by creating a workflow_dispatch event | remote-write |
<!-- END commands -->

## 開発

```sh
go build -o ghm ./cmd/ghm
make check      # tidy・フォーマット・lint・テスト・ビルド。CI も同じものを動かす
```

- 仕様は [Issue](https://github.com/kosuke9809/ghm/issues) にある。全体の順番は #28、共通の約束は #29、コマンドごとの仕様はそれぞれの Issue。用語は [GLOSSARY.md](GLOSSARY.md)。
- リリースは、`v` で始まるタグ（`v0.2.0` など）を push すると、[GoReleaser](https://goreleaser.com)（`.goreleaser.yaml`）が4つのバイナリと `checksums.txt` を作って Release に載せる。手元で試すには `go run github.com/goreleaser/goreleaser/v2@latest release --snapshot --clean`。

## ライセンス

[MIT](LICENSE)
