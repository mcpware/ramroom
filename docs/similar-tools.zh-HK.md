# 同類工具

[← README](../README.zh-HK.md) · [English](similar-tools.md)

## 2026-12-17

以下係功能比較，未做同機速度測試。之前表格保留 11 月版本嘅資料。

## 點樣揀適合自己嘅工具？

- [Ramroom](https://github.com/mcpware/ramroom) Claude Code 同 Codex 共用一條隊，參考過往用量，亦可以按設定回收閒置對話。
- [Claude Load](https://github.com/Gerrux/claude-load) 逐個 Claude Code 對話顯示 CPU 同 RAM 用量，另有 runq 排隊。
- [Hibernaut](https://github.com/abdulhaseeb7603/hibernaut) 集中處理閒置 Claude Code 對話，會檢查可能未送出嘅文字。
- [Membrake](https://github.com/DivMode/membrake) 喺 macOS 為大工作排隊，按實際用量調低預留。
- [Robosled](https://github.com/robosled/robosled) （前稱 coreslot）支援 Linux、WSL2 同 macOS，會停低可重跑嘅工作。
- [Hostslot](https://github.com/ryusenkei-inc/hostslot) 兼顧 CPU 同每個 worktree 嘅連接埠。
- [agent-queue](https://github.com/creatorofuniverses/agent-queue) 喺 Linux 分配 CPU 同記憶體額度。
- [agentop](https://github.com/thesatellite-ai/agentop) 方便手動檢查同關閉閒置對話。
- [oomph](https://github.com/AVGVSTVS96/oomph) 可以暫停迅速消耗記憶體嘅 Linux 程序。

## 2026-11-28


2026 年尾好多人同時撞到呢個問題，各自整咗工具。下面每個我都喺 2026 年 11 月 28 號讀過 README 同原始碼，Linux 用得嗰啲仲喺隔離環境入面行過。

| | 系統 | 開之前等夠 RAM | 記住每種指令用幾多 | RAM 唔夠嗰陣 | 暫停失控 | 熄 idle AI session 再救返 | 點通知 AI |
|---|---|---|---|---|---|---|---|
| **ramroom** | Linux、Mac、Windows | 有 | 有（最近 20 次峰值嘅 p90） | 按你揀嘅次序停，之後重新排隊或者重開 | 有（Windows 冇） | 有 | 直接送入開 job 嗰個 session |
| [hostslot](https://github.com/ryusenkei-inc/hostslot) | Linux、Mac、Windows | 有，仲有 CPU 位 | 有（按 repo＋指令記峰值） | 停最大嘅背景 job | 冇 | 冇 | 指令行嗰陣經 hook 講 |
| [coreslot](https://github.com/core-slot/coreslot) | Mac（Linux 試驗中） | 有 | 有（最近 20 次嘅 p90） | 殺最新嘅指令，佢哋會重新排隊 | 冇 | 冇 | hook 同指令輸出 |
| [membrake](https://github.com/DivMode/membrake) | Mac | 有 | 有（每種指令最大峰值） | 先凍結，再殺 | 有 | 冇 | 你自己設嘅指令（`--on-event`） |
| [memguard](https://github.com/tsmartin29/memguard) | Mac | 有（要自己報用量） | 冇 | 先暫停，再停最大嘅 session job | 有 | 冇 | Mac 通知 |
| [oomph](https://github.com/AVGVSTVS96/oomph) | Linux | 冇（經 hook 提醒） | 冇 | 暫停升得最快嘅 job | 有 | 冇 | 嗰個 AI 下一條指令嗰陣 |
| [clearway](https://github.com/AW-HTK/clearway) | Windows、WSL | 有（要自己報用量） | 冇 | 乜都唔做 | 冇 | 冇 | MCP 工具 |
| [agent-slots](https://github.com/staterijndael/agent-slots) | Mac、Linux | RAM 少嗰陣減位 | 淨係記行幾耐 | 乜都唔做 | 冇 | 冇 | hook |
| [oomguard](https://github.com/trentshaines/oomguard) | Mac | 冇 | 冇 | 殺最大嘅 job | 冇 | 冇 | 喺開 job 嗰個 AI 嘅 tmux 打字 |
| [agent-throttle](https://github.com/lucasrosati/agent-throttle) | Mac、Linux | RAM 夠先開多啲位 | 成部機一個 p90，唔分指令 | 乜都唔做（淨係有超時） | 冇 | 冇 | hook 訊息 |
| [earlyoom](https://github.com/rfjakob/earlyoom)、[nohang](https://github.com/hakavlad/nohang)、[systemd-oomd](https://www.freedesktop.org/software/systemd/man/latest/systemd-oomd.service.html) | Linux | 冇 | 冇 | 殺最大嘅程序或者 cgroup | 冇 | 冇 | 桌面通知（earlyoom、nohang） |
| [pueue](https://github.com/Nukesor/pueue) | Linux、Mac、Windows | 冇（固定同時行幾多個） | 冇 | 乜都唔做 | 人手 | 冇 | callback hook |

熄 idle session 已經唔係 ramroom 獨有。[Mac Memory Monitor](https://github.com/ryan-helou/MacMemoryMonitor) 喺 Mac 會暫停冇用緊嘅 Claude Code session，再教你用 `claude --continue` 救返；Claude Code 自己記憶體緊嗰陣都會停佢嘅背景 session（`claude agents`），pin 咗嘅最後先停；[Orca](https://github.com/stablyai/orca) 可以人手將成個 worktree 瞓低，之後再叫醒入面啲 agent。ramroom 多咗嘅係：Linux 同 Mac 嘅 terminal session 都做到，照你定嘅次序，而且同排隊一齊運作。

仲有幾個值得知：[Claude-Fleet](https://github.com/mbelsis/Claude-Fleet) 喺 Claude 開 subagent 之前睇剩幾多記憶體；[Nomi](https://github.com/Cookieboty/nomi-ai) 係一個 agent 工作台，有記憶體守護，會暫停佢自己開嘅 agent；[agent-jobq](https://github.com/AmirrezaYousefzadeh/agent-jobq) 係一部人同 agent 共用嘅 Linux server 用嘅 cgroup 排隊工具，有 EASY backfill。clearway、agent-jobq、membrake 同 coreslot 都係唔拖慢排頭先准細 job 插隊，ramroom 嘅插隊規則就係由佢哋度學返嚟。

如果 ramroom 唔啱你：hostslot 仲會幫每個 worktree 分 dev server port；membrake 嘅 Mac 研究係所有工具入面最詳細；淨係想 Linux 唔再卡死，用 earlyoom 最穩陣。
