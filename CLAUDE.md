# ghm

- 仕様は `docs/spec.md`、用語は `GLOSSARY.md`。
- コミットの前に `make check` を通す（`go mod tidy -diff`、フォーマット、golangci-lint、`go test -race`、ビルド）。CI も同じコマンドを動かす。
- フォーマットの崩れは `make fmt` で直す。

## ルールと、それを守らせているもの

| ルール | 守らせているもの |
| --- | --- |
| tidy・フォーマット・lint・テスト・ビルドを通す | `make check`（CI が ubuntu と macOS で同じものを動かす） |
| どのコマンドにも区分（`ghm.category`）を付ける | `internal/commands/category_test.go` |
| 資格情報を表示・ログ・JSON に出さない | `auth.Token` 型（秘密は `SetAuthHeader` からしか出ない） |
| 資格情報は GitHub の API ホストにだけ送る | `ghclient` の transport と、そのテスト |
| ADR は書かない。判断の理由は `docs/spec.md` に書く | なし（守らせる仕組みがない） |
