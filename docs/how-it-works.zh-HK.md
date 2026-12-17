# ramroom 點樣運作

[← README](../README.zh-HK.md) · [English](how-it-works.md)
最新預設同限制見 [0.2 設定](0.2.md)。


## 所以我整咗 ramroom

一般人會諗到嘅解決方法係定死個上限，例如「最多同時行兩個大 job」。job 細嗰陣咁做嘥 RAM，job 大嗰陣照樣會爆。ramroom 唔係數 job，係睇呢類 job 之前幾次實際用咗幾多，再睇而家仲有幾多位，先決定開唔開。

ramroom 係一個細程式，幫一部機嘅 RAM 做管理，等幾個 AI 有秩序咁分嚟用。佢做七樣嘢：

### 1. 開大 job 之前，先睇清楚有冇位

你個 AI 開大 job 嗰陣經 ramroom 開（`ramroom run -- 指令`，插件會教識佢）。ramroom 先睇而家仲有幾多 RAM、其他行緊嘅 job 霸咗幾多位、呢個 job 大概要幾多。夠位就即刻行，同平時一樣；唔夠位就排隊，有位自動開始。

佢會記住每類 job 之前用過幾多，下次就照估。你唔使自己估數。

**預留幾多點樣決定：**
- AI 開 job 嗰陣可以講個數，例如 `--mem 6G`。AI 知道今次做乜，例如數據大咗一倍。
- ramroom 記住同類 job 最近 20 次最高用到幾多，攞第 90 百分位。即係以前實際用過嘅數。
- 兩個都有就揀大嗰個，咁任何一邊估少咗都唔會爆。
- 第一次見嘅指令，就借相似指令嘅數：先搵頭兩個字一樣嘅（例如 `go test ./x` 借其他 `go test` 嘅數），再唔得就搵第一個字一樣嘅，攞佢哋最高用量嘅中位數。`python3 x.py`、`python -m 模組` 呢類就唔借，因為淨係知道用 python，睇唔出個 job 有幾大。乜都借唔到，先預留 1 GB。
- 一個全新嘅指令，第二個同類 job 要等第一個量完先開（最多等 2 分鐘）。咁就唔會出現兩個 30 GB 嘅新 job 都當自己得 1 GB、一齊開。
- 呢個數只係用嚟決定幾時開始，**唔係上限**。job 用多咗唔會被殺，ramroom 會記住，下次預多啲。

**排隊嗰陣，AI 知道幾時輪到佢：**
- 等位嘅訊息會講排頭嗰個大約幾點開得（「預計 06:31 左右，等 go test 完」）；如果縮細少少而家就入到，仲會講縮到幾多（「縮到 0.9 GB 或以下而家就入到：--mem 0.9G」）。AI 睇到就識自己揀等定縮細。
- 排隊次序：你自己置頂嘅（`ramroom bump`）排第一，跟住係 AI 寫咗原因標急嘅（`--urgent 原因`，每個 session 同一時間得一個、一日最多 10 次，被插隊嘅 session 會收到通知），之後係自動重開嘅、人開嘅、你列明係日常工作 folder 入面嘅，最後先到其他；同一級就先到先得。
- 後面嘅 job 想插隊，一定要唔拖慢排頭嗰個預計開始嘅時間。排頭嗰個等咗 20 分鐘之後，就冇人可以再插。如果排頭嗰個就算 ramroom 其他工作全部完晒都入唔到（其他程式佔住記憶體），佢唔會擋住條隊：會話佢知縮到幾多先入到，後面第一個入得到嘅就頂佢個位受保護。好細嘅 job（已知 256 MB 或以下）唔使排隊。

**公共緩衝，唔再逐個 job 霸位：**
- 而家唔係將每個行緊嘅 job 未用嘅預留加埋一齊扣，而係只留一個公共緩衝：行緊嘅 job 入面，最大嗰一個未用嘅預留。可用 − 公共緩衝 − 新 job 仲留到底線，就開。幾個 job 同時升到頂嘅機會細，但最大嗰個一定要頂得住。有 `--checkpoint --restart` 嘅 job 唔計。
- 如果用舊方法（全部加埋）入唔到、靠公共緩衝先入到，呢個 job 會標做 pooled，開嗰陣會話佢知；之後唔夠位，同一級入面 pooled 嘅先停，最新入場嗰個最先。

**要等嘅時候，AI 睇晒數字：**
- 等位嘅訊息會附一個細表：行緊嘅 job（邊個開、預留、用緊、10 分鐘內最高、最近 3 分鐘平穩定升緊、預多咗幾多），預多咗最多排先，最多 5 行。第一次排隊出一次，之後數字變咗 0.5 GB 以上或者有 job 完咗先再出，最多每分鐘一次。
- AI 睇完可以：調低人哋一個平穩、預多咗嘅 job（`ramroom reserve <id> <大細> --why "<原因>"`，一定要寫原因；唔可以調高人哋嘅、唔可以低過佢而家用緊；開嗰個 session 會收到通知連原因）、縮細自己（`--mem`）、或者等。

**預多咗會自動放返出嚟：**
- job 行咗 10 分鐘之後，預留會縮到「最近 10 分鐘最高用量 × 1.5」，最少留 512 MB。例如預留咗 6 GB，行咗 10 分鐘最高只係用過 2 GB，預留就縮到 3 GB，即刻放 3 GB 畀排緊隊嘅 job。
- job 之後真係用多咗，ramroom 計嘅係佢真正用緊嘅量，所以唔會當咗佢冇用。
- 做法跟 Google Borg 嘅論文（見「設計嘅根據」）。10 分鐘、1.5 倍、512 MB 係判斷，未實測調過。

### 2. 熄咗你好耐冇理嘅 AI session，慳返啲 RAM

RAM 就快唔夠，或者有 job 排隊等咗半個鐘都未有位嘅時候，ramroom 會搵一個你好耐冇同佢講嘢、又冇嘢做緊嘅 Claude session，熄咗佢。「好耐」預設係 65 分鐘，裝嘅時候會按你平時隔幾耐返嚟幫你定（見第 6 點）。每個大概可以慳返幾百 MB。

熄咗唔係刪咗：對話仲喺度。你之後打 `ramroom resume <名>`，佢會喺同一個 folder、帶住成段對話開返，好似冇熄過咁。

### 3. 就爆之前，照次序熄嘢

如果 RAM 都係就快用晒，ramroom 會一樣一樣咁熄，熄到夠位為止。次序由「最唔肉赤」開始：

1. 可以隨時熄嘅程式。預設係 **AI 控制嘅 browser**：AI 用 browser 幫你做嘢，用完成日唔記得熄，一個開住成日可以食幾 GB（我部手提就有一個開咗 24 個鐘、食緊 3.6 GB）。ramroom 靠啟動參數認佢哋（AI 控制嘅 browser 開嗰陣會帶 `--remote-debugging-port` 呢類標記），**你自己開嘅 browser 一律唔掂**。熄咗之後 AI 要用會自己再開。你仲可以加其他你知道隨時熄都冇損失嘅程式；裝嘅時候 Claude 會列出你部機最食 RAM 嘅程式畀你揀。
2. 好耐冇用嘅 AI session（之後可以救返）。
3. 識得自己存檔、之後會自動再排隊接住做嘅 job。
4. 識存檔但唔會自動再開嘅 job。
5. 其他經 ramroom 開嘅 job，用多過自己預咗最多嗰個先。

第 3 至 5 級入面，靠公共緩衝入場（pooled）嘅 job 先停，最新入場嗰個最先。

每個 job 被熄之前都有 60 秒時間存檔。用 `--restart` 開嘅 job 如果俾 kernel 因為冇 RAM 殺咗，會排返去隊頭、預留大啲再開（最多 3 次）。

計一個 job 用幾多，係成棵程序樹一齊計：一個 job 開咗 10 個 worker，就當 10 個 worker 計（Linux 用 cgroup，Mac 用 process group，Windows 用 Job Object）。

### 4. 監察失控嘅 job

有時一個 job 會突然發癲：程式有 bug、讀錯咗個大檔、無限咁儲嘢，RAM 一路升、停唔到。等到部機就爆先郁手，往往已經太遲。

ramroom 每秒都睇住每個 job 用幾多 RAM。以下三樣同時成立，就當佢失控：

1. 連續 3 分鐘，每一分鐘都比上一分鐘高，冇停過；
2. 呢 3 分鐘總共升咗 1 GB 以上；
3. 照佢而家嘅速度，10 分鐘內會食晒部機剩低嘅 RAM。

點解要三樣一齊：我用自己部手提 26,640 個正常完成嘅 job 嘅紀錄去試（2026 年 11 月 27 日計），淨係睇升得幾快分唔出，因為正常嘅大 job 都升得好快：用超過 1 GB 嘅 job，平均每分鐘升 1.1 GB（中位數；用「最高用量 ÷ 行咗幾耐」計，紀錄冇逐秒數據）。所以要「一路升唔停」加「就快食晒」先當失控。3 分鐘、1 GB、10 分鐘呢三個數係判斷，參考咗其他工具嘅做法（見「設計嘅根據」），未用真失控個案驗證過；預設淨係記低，就係為咗先睇吓佢會捉到乜。

捉到之後點做，裝嘅時候你揀：

- **淨係記低**（預設）：寫入紀錄，唔郁佢。適合頭幾日先睇吓佢捉到啲乜。
- **通知兼處理**：即刻通知開佢嗰個 AI session，講佢用咗幾多、升得幾快、幾耐會食晒；RAM 就快唔夠嗰陣先暫停佢（RAM 留住，乜都唔會冇），等 AI 決定 `ramroom thaw` 繼續定 `ramroom stop` 停；真係就爆就第一個停佢。

如果你部機以前試過俾系統因為冇 RAM 殺程序，裝嘅時候 Claude 會建議你揀「通知兼處理」，並講返係邊幾次。

### 5. job 有事，通知返負責嘅 AI 叫佢處理

AI 開咗個背景 job 之後可以繼續做其他嘢，唔使一直走去睇。job 有任何變化，ramroom 會直接將通知送入開佢嗰個 Claude session，Claude 一收到就會醒嚟處理：

| 發生咗乜 | 通知講乜 | Claude 會點做 |
|---|---|---|
| 排緊隊／開始咗 | 排第幾、點解要等；等咗幾耐 | 有需要就話你知 |
| 做完 | exit code、用咗幾耐、最高用咗幾多 RAM、log 喺邊 | 睇結果，同你報告 |
| 俾 ramroom 停咗（RAM 唔夠） | 點解停；有冇自動排返隊 | 冇自動重開嘅，話你知下次點開 |
| 俾系統殺咗（爆 RAM） | 用到幾多；有冇自動排返隊；冇嘅話下次要用幾多 `--mem` | 照建議重新開，或者同你傾 |
| 失控／俾暫停咗 | 用咗幾多、升得幾快、幾耐會食晒 | 睇 log，係 bug 就停咗佢，唔係就叫佢繼續 |

即係話，就算你唔喺電腦前面，job 出事都有人知、有人跟。前台 job（唔係背景行）就唔使通知，AI 本身就睇住佢嘅輸出。

### 6. 裝嗰陣先睇你平時點用

每個人用法唔同：有人成日同時開十幾個 session，有人得一兩個；有人跑大型回測，有人淨係寫網頁。裝嘅時候，ramroom 會讀你自己過去三個禮拜嘅 AI 對話紀錄同系統紀錄，再按你嘅習慣建議設定，唔係一套預設套落所有人度：

- 你平時隔幾耐返嚟同同一個 session 傾 → 幾耐先算「好耐冇理」（例如我部手提建議 90 分鐘，另一部 Mac 建議 130 分鐘）
- 你平時同時開幾多個 session → 熄 idle session 對你有幾大用
- 你部機以前有冇俾系統殺過程序、殺咗邊個 → 失控 job 要唔要處理、邊啲程式可以先熄
- 你邊啲指令行得耐或者俾殺過 → 建議用 `ramroom estimate` 先試跑估一估

### 7. 部機緊嗰陣提 AI 一句

插件有一個 hook（`ramroom hint`），平時一句都唔講。可用 RAM 一低過底線，佢就喺每條指令前面提 AI 一句，例如「記憶體緊：剩 2.9 GB，2 個 job 排緊隊；大指令用 `ramroom run`，開少啲 worker 同 browser」。部機就爆嗰陣，佢唔准 AI 開新 subagent，等有 job 完咗先開得。

另外有一個可選功能 `auto_queue`，預設熄：AI 有時會唔記得用 `ramroom run`，開咗之後，以前用過 1 GB 以上嘅指令會自動放入隊。日常細指令同未見過嘅指令一律唔郁。

## 叫你個 Claude 裝

將呢句講畀你個 Claude Code 聽：

```
幫我裝 ramroom：https://github.com/mcpware/ramroom
```

佢會自己行：

```
claude plugin marketplace add mcpware/ramroom
claude plugin install ramroom@mcpware
```

裝好之後，佢會先行 `ramroom survey`，用大約一分鐘讀你自己過去三個禮拜嘅 Claude Code 同 Codex 紀錄，同埋系統爆 RAM 嘅紀錄：你通常同時開幾多個 session、隔幾耐會返嚟、邊啲指令行得耐或者俾殺過。之後問你六條問題，每條都有預設答案，仲會用你自己嘅數字講點解咁建議，例如「你通常 90 分鐘內會返嚟同同一個 session 傾，所以建議 idle 90 分鐘先熄，唔係 65」：

1. RAM 唔夠嗰陣，有冇程式可以先熄？（預設：AI 控制嘅 browser；你自己開嘅唔掂）
2. 可唔可以熄好耐冇用嘅 Claude session？（預設：可以，之後救得返；Windows 喺嗰度測試過之前預設唔開）
3. 開機要唔要自動行？（預設：唔使，用到先開）
4. 邊啲 folder 係你日常做嘢用、要行先？（預設：冇）
5. 有 job 嘅 RAM 一路升、停唔到，要點處理？淨係記低，定係通知 AI 再暫停佢？（預設：淨係記低）
6. 要唔要將以前用過 1 GB 以上嘅指令自動放入隊？（預設：唔要）

插件裝咗三樣嘢：一個 skill（等 Claude 知幾時用 `ramroom run`、收到通知點做）、一個 monitor（背景 job 嘅通知送得入 session）、同埋上面講嘅 hook。第一次用嗰陣，插件會由 GitHub Releases 下載啱你部機嘅程式，再核對 SHA-256。

### 唔用插件

喺 [Releases](https://github.com/mcpware/ramroom/releases) 下載程式，或者：

```
go install github.com/mcpware/ramroom/cmd/ramroom@latest
ramroom setup --defaults
```

Linux、Mac、Windows 都用得。Codex 或者一般 terminal 一樣可以排隊同熄嘢，只係冇通知直接送入 session（`ramroom status` 會列出過去 24 個鐘嘅通知），亦都冇熄 session。Codex 都用得同一個 hook：`ramroom setup` 會印出要加入 `~/.codex/hooks.json` 嘅內容，唔會自己改你個檔。

## 指令

```
ramroom run [--mem 3G] [--label 名] [--checkpoint] [--restart] [--max-wait 秒] [--detach] [--urgent 原因] -- <指令...>
ramroom status [--json] [--top]      部機、job、隊、session、最近停過乜
ramroom stop <job-id>                叫一個 job 停
ramroom thaw <job-id>                繼續一個被 ramroom 暫停咗嘅 job
ramroom bump <job-id>                將排緊隊嘅 job 搬去最前（unbump 搬返原位）
ramroom reserve <job-id> <大細> [--why 原因]  人手改一個行緊嘅 job 預留幾多（AI 調低人哋嘅 job 要寫原因）
ramroom sessions                     有邊啲 Claude session、可唔可以熄
ramroom reap <名> [--force]          即刻熄一個 idle Claude session
ramroom resume <名>|--all            開返熄咗嘅 Claude session
ramroom estimate --sizes 1,3,10 --full 100 -- <有 {n} 嘅指令>
ramroom setup [--defaults | 選項]    寫設定檔
ramroom survey                       讀你最近嘅 session，建議設定
ramroom hint                         插件嘅 hook（由 stdin 讀 hook 嘅 JSON）
ramroom daemon [--dry-run|--shadow]  看守程式（有需要會自己開）
```

有一個細細嘅看守程式每秒睇一次記憶體。你唔使自己開佢：冇開嘅話，第一條 `ramroom` 指令會幫你開。設定放喺 `config.toml`（`ramroom status --json` 會印出路徑）。`ramroom estimate` 會用細啲嘅輸入試跑幾次，推算全份要幾多 RAM；增長唔係直線嘅話佢會講明。

## 點樣算「就爆」

可用記憶體低過硬底線，或者低過軟底線而部機已經辛苦緊，連續兩次量到，ramroom 就當係危險。兩條底線預設大約係總 RAM 嘅 13% 同 7%（30 GB 機即係 4 GB 同 2 GB），可以改。

| | 可用記憶體 | 「辛苦緊」睇乜 | 門檻 |
|---|---|---|---|
| Linux | `MemAvailable` | PSI memory `some avg10` | 10 |
| Mac | free＋speculative＋purgeable＋檔案頁 | 壓縮器滿咗幾多 | 60% |
| Windows | `ullAvailPhys` | commit 用量 ÷ commit 上限 | 90% |

Mac 同 Windows 嘅門檻係判斷，各自只係喺一部機對住正常讀數核對過。你部機唔夾嘅話，歡迎附上 `ramroom status --json` 開 issue。

## 佢唔會做嘅嘢

- **唔會限制 job 用幾多。** 你講嘅用量只係用嚟決定幾時開始，job 用多咗佢會記住，下次估多啲。
- **唔會掂你自己開嘅程式。** 預設只會熄 AI 開咗又唔記得熄嘅瀏覽器（靠自動化啟動參數認），你自己開嘅瀏覽器、編輯器、其他 app，你冇登記佢就唔郁。
- **唔會擋住 AI 嘅指令。** hook 平時乜都唔講，部機緊先提一句（`hint = "off"` 可以熄），就爆先唔准開新 subagent。預設唔改寫指令；你喺 `ramroom setup` 揀開 `auto_queue`，佢先會將以前用過 1 GB 以上嘅指令改成經 `ramroom run` 行，同埋話 AI 知。唔經 ramroom 開嘅嘢照行。

## 已知限制

- 除非你開咗 `auto_queue`，否則要靠 AI 自己合作：要經 `ramroom run` 開嘅 job 先會排隊。唔經佢開嘅程序，ramroom 淨係喺兩個情況會停：係 Claude 或者 Codex 開、又睇落失控（而且你揀咗失控要出手）；或者你登記咗佢。
- Mac：ramroom 用你自己個戶口行，只管到你自己嘅程序。macOS 嘅 kernel 唔會殺失控嘅 terminal 指令，所以喺部 Mac 卡死之前，擋住佢哋嘅就只有 ramroom。
- Windows：唔可以暫停失控 job；背景（`--detach`）job 只可以直接停，唔可以先叫佢存檔；記憶體用 commit 計，會睇落多過真正喺 RAM 入面嘅量；熄閒置 session 預設唔開，喺 Windows 測試過先開。`ramroom setup` 印出嘅 Codex hook 未喺 Windows 版 Codex 試過。
- Mac 同冇 systemd 嘅 Linux 每秒先量一次，短過一秒嘅高峰可能會漏；自己脫離 process group 嘅程序（daemonize）亦都計唔到。
- 通知靠 Claude Code 嘅 plugin monitor，呢個功能 Claude Code 自己標住「實驗中」。session 名係讀 `~/.claude/sessions/`，呢個格式冇官方文件。
- Linux 上會讀自己所在 cgroup 嘅記憶體上限（Docker、devcontainer、systemd scope、CI），只計上限之下剩低嘅位，預設底線都由個上限計（最少 256 MB，硬底線最少 128 MB，唔係 1 GB 同 512 MB），未見過嘅指令估上限嘅四分一（最多 1 GB），咁 2 GB 嘅 container 都開得到 1 GB 嘅 job。cgroup v1 唔讀（只睇成部機）。macOS 同 Windows 只睇成部機剩幾多。cgroup 用量包埋 kernel 可以放走嘅檔案快取，所以顯示嘅剩位可能少過真係用得嘅。
- Linux 有 systemd 嘅話，job 喺自己嘅 user scope 行，唔喺叫 `ramroom run` 嗰個程式嘅 cgroup 入面。所以 caller 嘅上限只會令 ramroom 小心啲，唔會限住個 job。Docker、CI 想用 container 上限限住 job，就用 process group 模式（`RAMROOM_NO_SYSTEMD=1`；冇 systemd user manager 嘅時候本身就係咁）。process group 模式入面，job 被 SIGKILL 殺而 ramroom 冇停過佢，會當係冇記憶體被殺（讀到 cgroup 嘅 `oom_kill` 數就用嚟確認），所以 `--restart` 喺度都照用得。
- Windows 冇 Git Bash 嘅話，hook 會用 PowerShell 行，呢個情況未測試過。
- Claude Code 嘅 Bash 工具入面，如果你自己 PATH 已經有一個 `ramroom`，會用咗嗰個，唔係插件嗰個。之前人手裝過嘅話，刪咗或者更新咗佢。
