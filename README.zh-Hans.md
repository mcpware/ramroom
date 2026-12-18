# Ramroom

**README · 10 languages**

[English](README.md) · [廣東話](README.zh-HK.md) · **简体中文** · [日本語](README.ja.md) · [한국어](README.ko.md) · [Deutsch](README.de.md) · [Español](README.es.md) · [Français](README.fr.md) · [Português](README.pt.md) · [Русский](README.ru.md)

## Claude Code 和 Codex 占满内存，电脑卡死怎么办？

Ramroom 帮 Claude Code 和 Codex 分配内存。多个 AI 可以继续并行工作，内存不足时让大型任务排队。

[简体中文 · Ramroom ↗](https://mcpware.github.io/ramroom/zh-hans/) · [English](README.md)

一个智能体忘了关浏览器，另一个还开着旧会话。两边同时开始数据分析时，都以为剩余的内存可以全部归自己用。

Ramroom 让所有智能体共用一个队列。它在任务启动时预留内存，参考同类命令的历史用量，在实际用量稳定后释放多余的预留空间。

### 以 16 GB 内存的电脑为例

| 未使用 Ramroom | 使用 Ramroom |
| --- | --- |
| ![未使用 Ramroom](docs/img/without.jpg) | ![使用 Ramroom](docs/img/with.jpg) |
| 测试要 3 GB，回测要 7 GB，构建要 4 GB，没关的浏览器还占着 3 GB。加起来要 17 GB，只有 16 GB 内存的电脑可能会卡死。 | 测试和构建同时运行，7 GB 的回测先排队。内存不足时，可以让 Ramroom 优先关闭 AI 遗留的浏览器。 |

## 快速上手

### Claude Code

```
/plugin marketplace add mcpware/ramroom
/plugin install ramroom@mcpware
```

接着对 Claude 说 “`set up ramroom`”。

### Codex · Linux / macOS / Windows

[下载 · Linux / macOS / Windows ↗](https://github.com/mcpware/ramroom/releases/latest)

下载对应系统的程序，放入 PATH，然后运行以下命令。把 analysis.py 换成自己的脚本。

```sh
ramroom setup
ramroom board
ramroom run -- python3 analysis.py
```

运行 `ramroom setup` 后，按提示把钩子加到 `~/.codex/hooks.json`。

### 每个 Git worktree 都要单独设置吗？

不用。同一台电脑、同一个用户账号下的 worktree 默认共用一个队列。在各自的目录里用 `ramroom run -- <命令>` 启动大型任务。内存够就能并行运行，不够就先等一等。在哪个目录运行 `ramroom board` 都能看到同一个队列。

### 小任务也要等吗？

内存够用就能并行运行。已知用量小的命令有快速通道。例如任务申请了 8 GiB，只用了 2 GiB，稳定两分钟后，排队时可以按 3 GiB 计算。

### 会关闭我的会话吗？

可以在设置时选择。Ramroom 能关闭符合条件的闲置 Claude 会话和自动化浏览器。已保存的对话可以恢复，未发送的草稿可能丢失。

[工作原理 ↗](docs/how-it-works.md) · [对比同类工具 ↗](docs/similar-tools.md) · [MIT](LICENSE)
