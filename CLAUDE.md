# ghm

- 仕様は GitHub の Issue にある。全体の順番は #28、共通の約束は #29、コマンドごとの仕様はそれぞれの Issue。用語は `GLOSSARY.md`。
- 仕様を変えるときは、その Issue の本文を直す。
- コミットの前に `make check` を通す（`go mod tidy -diff`、フォーマット、golangci-lint、`go test -race`、ビルド）。CI も同じコマンドを動かす。
- フォーマットの崩れは `make fmt` で直す。

## ルールと、それを守らせているもの

| ルール | 守らせているもの |
| --- | --- |
| tidy・フォーマット・lint・テスト・ビルドを通す | `make check`（CI が ubuntu と macOS で同じものを動かす） |
| どのコマンドにも区分（`ghm.category`）を付ける | `internal/commands/category_test.go` |
| どのコマンドにも gh での対応を書く（無ければ無いと書く） | `internal/commands/gh.go` の `ghCommands` と `agent_help_test.go` |
| README のコマンド表はコマンドの定義と合わせる（`make generate` で作る） | `internal/commands/readme_test.go` |
| 端末でないときの出力（stdout・stderr・終了コード、`--json` も）は1バイトも変えない。変えるときは `make golden` で作り直し、差分をレビューする | `internal/commands/golden_test.go` と `testdata/golden/`（テストが動かした ghm の出力を全部記録する） |
| agent-help は 30,000 文字に収める（エージェントが1回で読める量） | `agent_help_test.go` |
| agent-help・スキル・レシピには ghm にあるコマンドだけを書く | `agent_help_test.go` と `skill_export_test.go` |
| `gh` を呼ばない（`gh` を使えない環境のためのツールなので、あれば使うという作りにもしない） | `internal/commands/no_gh_test.go` |
| 資格情報を表示・ログ・JSON に出さない | `auth.Token` 型（秘密は `SetAuthHeader` からしか出ない） |
| 資格情報は GitHub の API ホストにだけ送る | `ghclient` の transport と、そのテスト |
| git を動かすテストは、呼び出し元の `GIT_*` を引き継がない（`git rebase --exec` の中で本物のリポジトリに書かないため） | `internal/gittest` を呼ぶ各パッケージの `TestMain` |
| ADR は書かない。判断の理由は対応する Issue に書く | なし（守らせる仕組みがない） |
