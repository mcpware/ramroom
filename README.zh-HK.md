<div align="center">

# Ramroom

**README · 10 languages**

[English](README.md) · **廣東話** · [简体中文](README.zh-Hans.md) · [日本語](README.ja.md) · [한국어](README.ko.md) · [Deutsch](README.de.md) · [Español](README.es.md) · [Français](README.fr.md) · [Português](README.pt.md) · [Русский](README.ru.md)

### Claude Code 同 Codex 共用一部機，點樣避免爆 RAM？

Claude Code 同 Codex 都見到仲有 10 GB RAM，各自開一份要 6 GB 嘅分析，部機就可能卡死。Ramroom 會幫先開嗰份預留 RAM，第二份等夠位先開。細 job 夠位照行。

[點解整 Ramroom](https://dev.to/ithiria894/ever-had-your-ai-agents-freeze-your-computer-3j8e) · [試吓排隊測試](docs/queue-checks.md)

<a href="https://github.com/mcpware/ramroom/releases"><img alt="release" src="https://img.shields.io/github/v/release/mcpware/ramroom?style=flat-square"></a> <img alt="Linux, macOS, Windows" src="https://img.shields.io/badge/platform-Linux%20%7C%20macOS%20%7C%20Windows-blue?style=flat-square"> <img alt="one Go binary" src="https://img.shields.io/badge/one%20Go%20binary-no%20dependencies-00ADD8?style=flat-square"> <a href="LICENSE"><img alt="MIT" src="https://img.shields.io/badge/license-MIT-green?style=flat-square"></a>

**[安裝](#安裝) · [Git worktree](#每個-git-worktree-都要設定一次) · [點樣運作](docs/how-it-works.zh-HK.md) · [同其他工具比](docs/similar-tools.zh-HK.md) · [設計嘅根據](docs/design-sources.zh-HK.md) · [English](README.md)**

[廣東話 · Ramroom ↗](https://mcpware.github.io/ramroom/zh-hk/)

</div>

<p align="center"><img src="docs/img/cover.jpg" alt="部𨋢個樣似部手提，牌仔寫住 MAX 16 GB，入面已經有 6 GB 同 4 GB 箱。戴煲呔嘅帶位機械人畀拎住 1 GB 箱嗰隻入，派張「搭下一轉」嘅飛畀拎住 12 GB 箱嗰隻。" width="800"></p>

## 安裝

喺 Claude Code 入面：

```
/plugin marketplace add mcpware/ramroom
/plugin install ramroom@mcpware
```

然後同 Claude 講 **「set up ramroom」**。佢會先睇你過去三個星期嘅對話，再問你六條短問題，每條都有用你自己啲數建議嘅答案。

<details>
<summary>唔用插件、用 Codex，或者一般 terminal</summary>

去 [Releases](https://github.com/mcpware/ramroom/releases) 下載，或者：

```
go install github.com/mcpware/ramroom/cmd/ramroom@latest
ramroom setup --defaults
```

Codex 同一般 terminal 一樣可以排隊同熄嘢，只係通知唔會直接送入 session；`ramroom status` 會列出過去 24 個鐘嘅通知。`ramroom setup` 會印出要加入 `~/.codex/hooks.json` 嘅 hook。
</details>

用 Homebrew 安裝（macOS 同 Linux）

```sh
brew tap mcpware/ramroom https://github.com/mcpware/ramroom
brew install mcpware/ramroom/ramroom
ramroom setup
```

## 點解我整呢個

我當部 Ubuntu 手提係 server 咁用，平時都係遙距連入去。啲 AI 開完 Chrome 冇熄，舊 session 又一直開住，我根本唔會坐喺部機前面幫佢哋執手尾。

有時 Claude Code 同 Codex 一齊開大型 Python 分析，部機就連滑鼠、鍵盤都冇反應。我想畀佢哋知道其他 job 就嚟要用幾多 RAM，唔夠位就自己排隊。

<p align="center"><img src="docs/img/problem.jpg" alt="幾隻機械人都覺得好夠位，一齊將箱塞入手提，RAM 條爆裂，畫面寫住 FROZEN" width="640"></p>

<table>
<tr><th width="50%">冇 ramroom</th><th width="50%">有 ramroom</th></tr>
<tr><td>

<img src="docs/img/without.jpg" alt="四隻機械人一齊將 3、7、4、3 GB 箱塞入手提，RAM 條變紅，畫面寫住 FROZEN，連游標都結埋冰。" width="100%">

```
跑測試      3 GB  ┐
回測        7 GB  ├ 一齊開
build       4 GB  │
舊 browser  3 GB  ┘
16 GB 部機要 17 GB
→ 成部機 freeze 咗
```

</td><td>

<img src="docs/img/with.jpg" alt="帶位機械人先閂咗個舊 browser 視窗，3 GB 箱入到去，拎住 7 GB 箱嗰隻就揸住張「大約 06:31 輪到你」嘅飛等。藍綠色嘅 RAM 條一直喺虛線下面。" width="100%">

```
跑測試      3 GB  行緊
回測        7 GB  排隊：「大約 06:31 輪到你」
build       4 GB  行緊
舊 browser  3 GB  唔夠位就最先熄
→ 盡量留位畀其他工作*
```

</td></tr>
</table>

<sub>* 盡力而為：如果一個 job 脹得快過任何嘢騰得出位，kernel 照樣會出手。12 日入面發生過一次（見下面真數字）。</sub>

## 佢做乜

<p align="center"><img src="docs/img/funnel.jpg" alt="幾隻機械人將 3、7、4、1 GB 箱掟入手提上面個玻璃漏斗。啲箱喺窄口排隊，帶位機械人扭個掣，每次放一箱落去，RAM 條一直喺虛線下面。" width="720"></p>

- **大 job 排隊。**`ramroom run -- <指令>` 有位就即刻開，同直接行一模一樣；冇位就等，AI 會收到大約幾時輪到。
- **按以往用量估 RAM。** Ramroom 會睇指令參數同之前幾次用過幾多 RAM，估今次要留幾多。
- **先熄最唔緊要嘅。**真係唔夠位，就照你嘅次序：AI 唔記得熄嘅 browser、成個鐘冇人理嘅 Claude session、識得接住做嘅 job，最後先到其他。
- **AI 會收到通知。**背景 job 完咗、排緊隊、俾人殺咗，開佢嗰個 session 都會收到通知，你唔喺度 Claude 都可以處理。
- **睇隊列。** 用 `ramroom board` 睇邊個行緊、等緊同已經完咗。亦可以睇[閒置 session 同記憶體保護設定](docs/0.2.md)。
- **細工作有快線。** 已知用量細嘅工作，夠位就可以行先。

**設定時記得揀清楚可以熄啲乜。** RAM 唔夠時，Ramroom 可以先關閉 AI 控制嘅瀏覽器。Linux 同 macOS 預設亦可以關閉符合條件、閒置咗 65 分鐘嘅 Claude Code session，Windows 預設關咗呢個功能。用 `ramroom resume <名>` 可以重開已儲存嘅對話，未送出嘅草稿就可能會冇咗。

<table>
<tr><td align="center" width="50%"><img src="docs/img/queue.jpg" alt="孭住 7 GB 箱嘅機械人拎住「大約 06:31 輪到你」嘅飛等，細箱直接入"><br><sub>大 job 等位，細嘢直接入</sub></td><td align="center" width="50%"><img src="docs/img/order.jpg" alt="五級樓梯：browser、idle、resumable、checkpoint、the rest，箭咀寫 closed first"><br><sub>唔夠位就照你嘅次序熄嘢</sub></td></tr>
<tr><td align="center" width="50%"><img src="docs/img/sleep.jpg" alt="瞓着咗嘅機械人放入寄存櫃，之後出返嚟記得晒"><br><sub>閒置 session 瞓一陣，救返對話全部喺度</sub></td><td align="center" width="50%"><img src="docs/img/notice.jpg" alt="信鴿由完成咗嘅箱送信去夜晚枱前嘅機械人"><br><sub>開 job 嘅 session 會收到結果</sub></td></tr>
<tr><td align="center" colspan="2"><img src="docs/img/runaway.jpg" alt="帶位員用望遠鏡睇住一個每分鐘都脹大嘅 job，手放喺暫停掣上" width="400"><br><sub>一路脹大嘅 job 會被標出嚟，或者暫停</sub></td></tr>
</table>

### 每個 Git worktree 都要設定一次？

唔使。同一部機、同一個用戶，預設所有 worktree 都共用一條隊。就算五個 agent 各自喺唔同 worktree 做嘢，夠 RAM 就可以一齊行。每個 job 仍然喺自己嘅目錄跑。

例如一個 worktree 跑測試，另一個做分析。喺各自嘅 terminal 用 `ramroom run` 開 job，跟住喺任何一邊打 `ramroom board` 都睇到同一條隊。

一般指令唔會自動排隊。想幫已知食 RAM 嘅指令自動排隊，要裝好 hook 再開 `auto_queue`，預設係關嘅。如果你特登將 `RAMROOM_STATE_DIR` 指去唔同目錄，就會分開排隊。

## 平時點用

冇位嗰陣，AI 會見到呢段（訊息預設係英文，設定 `language = "yue"` 就用廣東話）：

```
$ ramroom run --mem 6G -- python3 train.py
ramroom: queued (#1) train.py: not enough RAM: 13000 MB free − 4658 MB reserved by running jobs, not used yet (shared buffer) − this job 6144 MB = 2198 MB, must keep ≥4096 MB; expected around 16:17 (when backtest ends); with 4.1 GB or less it would start now (--mem 4.1G)
ramroom: waited 10 s, starting now: train.py
```

```
ramroom run --mem 3G -- python3 train.py   # 大 job 排隊
ramroom status                             # 行緊乜、排緊乜、仲有幾多位
ramroom resume --all                       # 救返俾 ramroom 熄咗嘅 session
```

其他嘢（全部指令、熄嘢次序、每個系統點樣算「就爆」、已知限制）喺[點樣運作](docs/how-it-works.zh-HK.md)。

## 我部手提嘅真數字

以下係舊版 ramd（Python）喺 Linux 跑咗 12 日嘅紀錄。

<table>
<tr>
<td align="center" width="25%"><b>25,868</b><br>個 AI job 經佢開<br><sub>12 日，一部手提</sub></td>
<td align="center" width="25%"><b>2,218</b><br>個 job 排咗隊<br><sub>中位數等 56 秒</sub></td>
<td align="center" width="25%"><b>44</b><br>個閒置 session 熄咗騰位<br><sub>全部救得返</sub></td>
<td align="center" width="25%"><b>0</b><br>次要重開機<br><sub>差啲爆咗 3 次</sub></td>
</tr>
</table>

2026 年 11 月 16 至 27 日，Claude Code 同 Codex 喺我部 30 GB RAM 嘅手提同時做數據分析。

| | |
|---|---|
| 經佢開嘅 job | 25,868 個，由 378 個唔同 session 開 |
| 用超過 1 GB／超過 4 GB 嘅 job | 2,426／451 個（最大一個 15.9 GB） |
| 要排隊嘅 job | 2,218 個，中位數等 56 秒 |
| RAM 跌到 2 GB 以下 | 3 次。兩次 ramroom 及時騰到位，kernel 一個程序都冇殺。11 月 23 號嗰次有一個 job 自己脹到 19 GB，脹得快過 ramroom 騰位，kernel 最後殺咗佢同另外 2 個程序。部機一次都唔使重開 |
| 為咗騰位熄咗嘅 idle session | 44 個；之後救返 12 個 |

計呢啲數嘅 script 喺 machine-coordination repo（`analysis/實戰統計.py`），直接讀 ramroom 自己嘅 log。測試行嘅 job 分開計，冇算入去。

### 用之前同用之後

ramroom（當時叫 ramd）11 月 16 號開始喺我部手提行。kernel log 留到 11 月 1 號，所以可以將之前兩個禮拜同之後兩個禮拜擺埋一齊睇：

| | 11 月 1–15 日，未用 | 11 月 16–29 日，用緊 |
|---|---|---|
| 全機爆 RAM 被系統終止嘅程序 | 5 次事故，共 15 個程序 | 啟動後一次事故，共 3 個程序。11 月 16 日啟動前另有一個程序被終止。|
| 要強制重開機 | 1 次 | 0 次 |

有兩點要講清楚。成部機卡死唔一定有 log，因為可能 kernel 嘅 OOM killer 未出手，部機已經郁唔到，所以第一行係最少有咁多次。兩段時間我做嘅嘢亦唔一樣，所以唔係對照實驗。數字由 `/var/log/kern.log*` 同 `last -x` 嚟，用 machine-coordination repo 嘅 `analysis/前後對比.py` 計。

## 常見問題

### 排隊會唔會做慢咗？

2026 年 11 月 28 日用舊版 `0ebfb76` 喺 Linux 做咗十組配對測試，每組四份數據分析，共用 6 GiB 上限。排隊後有八組記憶體壓力時間較短，四組平均完成時間較快。兩邊都冇發生記憶體耗盡殺程序，未能由呢個測試推斷可以避免幾多次死機。見[比較圖](https://mcpware.github.io/ramroom/benchmark/)同[原始紀錄](evidence/)。

### 點解幾個 AI 都話夠 RAM，一齊開工又會卡死？

兩份分析可以同時見到仲有 10 GiB，各自打算用 6 GiB。Ramroom 喺每份工作獲批嗰刻就預留位置，等下一個 AI 知道有幾多 RAM 已經畀人訂咗。[重做呢個測試](docs/queue-checks.md)

### AI 預多咗，會唔會阻住其他人？

Ramroom 參考同類指令過去嘅用量。工作報 8 GiB，連續兩分鐘穩定用 2 GiB，排隊時計嘅用量可以降到 3 GiB。輸入 `ramroom board` 可以睇全機額外預留咗幾多。

### 無經 Ramroom 開嘅程式都要排隊？

一般只會排經 `ramroom run` 提交嘅工作。Claude Code 可以選擇啟用 `auto_queue`，幫部分已知食 RAM 嘅指令排隊。正常用電腦唔需要每次都經 Ramroom。

### 同時開幾個 Claude Code session，點樣唔俾佢哋搞冧部機？

裝插件，等 Claude 經 `ramroom run` 行大指令。咁啲 job 就會等位，唔會一齊湧入去；如果記憶體都係就快唔夠，ramroom 會喺 kernel 出手之前，照你揀嘅次序騰位。

### ramroom 會唔會限制一個 job 用幾多記憶體？

唔會。`--mem` 只係決定 job 幾時可以開。job 用多過佢講嘅都得，ramroom 會留意到，記低新嘅峰值下次用；如果部機去到危險，呢個 job 就照停嘢次序排。

### 佢會唔會熄咗我個 browser 或者編輯器？

你自己開嘅唔會。預設除咗 ramroom 自己嘅 job，佢只可能熄兩樣嘢：AI 控制嘅 browser（靠自動化啟動參數認）同 idle 嘅 Claude Code session（救得返）。其他嘢要你登記咗先會郁。

### 俾 ramroom 停咗嘅 job 會點？

佢會收到 SIGTERM（Windows 係 Ctrl+Break），有 60 秒存檔。用 `--checkpoint --restart` 開嘅，有位之後會自己再排隊接住做。冇用嘅，通知會講下次開要用幾多 `--mem`。

### Codex 或者其他 agent 用唔用得？

任何指令都可以排隊。Linux 可選擇開啟 [Codex 閒置回收](docs/0.2.md)，只限已斷開 tmux 嘅本機終端。直接通知仍然只支援 Claude Code。

## 現況

最新版本 [0.3.0](https://github.com/mcpware/ramroom/releases/latest)。Linux 已通過單元測試同並行讀寫檢查。macOS 同 Windows 已交叉編譯，今版未喺兩個系統實機驗證。

由 [PokeClaw](https://github.com/agents-io/PokeClaw)、[Cross-Code Organizer](https://github.com/mcpware/cross-code-organizer)嘅作者做嘅。

插圖用 Google Gemini 畫。

## 授權

MIT
