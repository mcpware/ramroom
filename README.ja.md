# Ramroom

**README · 10 languages**

[English](README.md) · [廣東話](README.zh-HK.md) · [简体中文](README.zh-Hans.md) · **日本語** · [한국어](README.ko.md) · [Deutsch](README.de.md) · [Español](README.es.md) · [Français](README.fr.md) · [Português](README.pt.md) · [Русский](README.ru.md)

## Claude Code と Codex でメモリ不足？PC が固まるときの対処法

Ramroom は Claude Code と Codex のメモリ使用を調整します。AI は並行して作業を続け、メモリが足りないときは重い処理が順番を待ちます。

[日本語 · Ramroom ↗](https://mcpware.github.io/ramroom/ja/) · [English](README.md)

一方がブラウザを閉じ忘れ、もう一方は古いセッションを開いたまま。同時にデータ分析を始めると、どちらも同じ空きメモリを使えると判断してしまいます。

Ramroom は共通のキューで開始時にメモリを予約します。過去のコマンドから必要量を学び、使用量が安定すると余分な予約を解放します。

### メモリ 16 GB の PC の例

| Ramroom なし | Ramroom あり |
| --- | --- |
| ![Ramroom なし](docs/img/without.jpg) | ![Ramroom あり](docs/img/with.jpg) |
| テストに 3 GB、バックテストに 7 GB、ビルドに 4 GB。開いたままのブラウザが 3 GB 使っていると、合計 17 GB になり、メモリ 16 GB の PC が固まることがあります。 | テストとビルドは並行して実行し、7 GB のバックテストは順番を待ちます。メモリが足りないときは、AI が閉じ忘れたブラウザを先に終了するよう設定できます。 |

## 使い方

### Claude Code

```
/plugin marketplace add mcpware/ramroom
/plugin install ramroom@mcpware
```

次に Claude に「`set up ramroom`」と伝えます。

### Codex · Linux / macOS / Windows

[ダウンロード · Linux / macOS / Windows ↗](https://github.com/mcpware/ramroom/releases/latest)

お使いの OS 用の実行ファイルを PATH に置き、以下のコマンドを実行します。analysis.py はご自分のスクリプトに置き換えてください。

```sh
ramroom setup
ramroom board
ramroom run -- python3 analysis.py
```

`ramroom setup` の案内に従い、`~/.codex/hooks.json` にフックを追加します。

### Git の worktree ごとに設定が必要ですか？

必要ありません。同じマシンで同じユーザーが使う worktree は、デフォルトでキューを共有します。重い処理は `ramroom run -- <コマンド>` で起動してください。メモリに余裕があれば並行して実行できます。どの worktree からでも `ramroom board` で共有キューを確認できます。

### 小さな処理も待ちますか？

空きがあれば並行して実行できます。軽いと分かっているコマンドは優先されます。8 GiB を申請しても使用量が 2 GiB で 2 分間安定すれば、キューでは 3 GiB として扱えます。

### セッションが閉じられることはありますか？

設定により、条件を満たす休止中の Claude セッションや自動操作中のブラウザを閉じます。保存した会話は再開できますが、未送信の文章は失われることがあります。

[仕組み ↗](docs/how-it-works.md) · [他のツールと比較 ↗](docs/similar-tools.md) · [MIT](LICENSE)
