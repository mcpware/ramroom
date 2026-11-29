<h1 align="center">ramroom</h1>

<p align="center"><strong>一部手提同時開十個 Claude Code 同 Codex，都唔會卡死，kernel 亦唔會殺錯嘢。</strong></p>

<p align="center">AI 開大 job 之前先排隊等位，ramroom 仲會話佢大約幾時輪到；就爆之前，佢會照你揀嘅次序先熄啲唔緊要嘅嘢。</p>

<p align="center"><a href="#叫你個-claude-裝">一句話安裝</a> · <a href="README.md">English</a></p>

由 2026 年 11 月 16 號起一直喺我自己部手提行緊：378 個 session 開過 25,868 個 job，見[真數字](#真數字)。

一個 Go 程式，Linux、Mac、Windows 都用得，MIT 授權。

![另一個 session 嘅 7 GB 回測行緊，訓練 job 排隊，收到預計幾時輪到，之後自己開始](docs/demo.gif)

<sub>模擬示範：用測試設定將可用 RAM 固定喺 13 GB，等每次排隊情況都一樣；指令、訊息同等待都係真嘅 ramroom。用 [vhs](https://github.com/charmbracelet/vhs) 由 [`docs/demo/demo.tape`](docs/demo/demo.tape) 錄。</sub>

例如另一個 session 啱啱開咗個 7 GB 嘅 build，呢個測試就排隊等，唔會逼爆部機：

```
$ ramroom run --mem 7G -- go test ./...
ramroom: queued (#1) go test: not enough RAM: 13349 MB free − 7166 MB shared buffer − this job 7168 MB = -985 MB, must keep ≥4097 MB
ramroom: waited 36 s, starting now: go test
ok  	github.com/mcpware/ramroom/cmd/ramroom	0.006s
ok  	github.com/mcpware/ramroom/internal/daemon	0.219s
...
```

（訊息預設係英文；設定 `language = "yue"` 就會用廣東話。）

---

## 問題：AI 互相唔知對方食緊幾多 RAM

而家好多人一次開幾個 AI 幫手做嘢，Claude Code、Codex 各自一個 session。

- **每個 session 本身已經食 RAM。** 我部手提而家開住 17 個 Claude Code，淨係佢哋自己就食咗 5.6 GB，平均每個 335 MB。仲未計佢哋開嘅嘢。
- **真正食 RAM 嘅係佢哋開嘅 job。** 跑測試、跑回測、build、訓練模型，一個 job 可以食幾 GB。
- **佢哋互相唔知對方。** 每個 AI 只知自己想跑乜，唔知隔籬用緊幾多、等陣會用幾多。四個 AI 喺同一分鐘各自開一個大 job，每個都覺得「應該夠位」，加埋就爆。

爆咗會點：Linux 會卡死幾分鐘，跟住 kernel 揀最大嗰個程序嚟殺，好多時就係你所有 AI 住緊嗰個 terminal，一次過冇晒。Mac 會一路用 swap 用到磁碟滿。Windows 會開唔到新記憶體，啲程式亂咁死。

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

## 真數字

舊版（Python）喺我部手提（30 GB RAM，Linux）行咗 11 日，2026 年 11 月 16 至 27 日，同一時間有好多個 Claude Code 同 Codex 跑數據 job：

| | |
|---|---|
| 經佢開嘅 job | 25,868 個，由 378 個唔同 session 開 |
| 用超過 1 GB／超過 4 GB 嘅 job | 2,426／451 個（最大一個 15.9 GB） |
| 要排隊嘅 job | 2,218 個，中位數等 56 秒 |
| RAM 跌到 2 GB 以下 | 3 次。兩次 ramroom 及時騰到位，kernel 一個程序都冇殺。11 月 23 號嗰次有一個 job 自己脹到 19 GB，脹得快過 ramroom 騰位，kernel 最後殺咗佢同另外 2 個程序。部機一次都唔使重開 |
| 為咗騰位熄咗嘅 idle session | 44 個；之後救返 12 個 |

計呢啲數嘅 script 喺 machine-coordination repo（`analysis/實戰統計.py`），直接讀 ramroom 自己嘅 log。測試行嘅 job 分開計，冇算入去。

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

## 設計嘅根據

ramroom 入面差唔多冇一樣嘢係我自己發明。每條規則都係由論文、kernel 或者作業系統嘅官方文件、或者其他工具嘅原始碼搬過嚟，再用我部手提嘅紀錄核對。邊個數係我自己判斷、冇來源嘅，我會直接講。以下引文 2026 年 11 月 27、28 號對住原文再讀過一次。

**點量「仲有幾多 RAM」**

| ramroom 做咩 | 根據 |
|---|---|
| Linux 睇 `MemAvailable`，唔係「free 加 cached」 | Kernel 文件（[proc.rst](https://docs.kernel.org/filesystems/proc.html)）："An estimate of how much memory is available for starting new applications, without swapping." 加呢個數嘅 [commit](https://github.com/torvalds/linux/commit/34e431b0ae398fc54ea69ff85ec700722c9da773)（Rik van Riel，2014）講明將 free 同 cached 加埋 "is pretty much guaranteed to be wrong today"。 |
| Linux「部機辛苦緊」睇 PSI memory `some avg10` | Kernel 文件（[psi.rst](https://docs.kernel.org/accounting/psi.html)）：「至少有啲程序等緊記憶體」嘅時間比例。門檻 10 係我部手提 11 月 7 號起一直用緊嘅數，冇 benchmark 過。 |
| Windows 睇 `ullAvailPhys` | 微軟（[MEMORYSTATUSEX](https://learn.microsoft.com/en-us/windows/win32/api/sysinfoapi/ns-sysinfoapi-memorystatusex)）："the sum of the size of the standby, free, and zero lists." 「辛苦緊」睇 commit 用量除 commit 上限（[PERFORMANCE_INFORMATION](https://learn.microsoft.com/en-us/windows/win32/api/psapi/ns-psapi-performance_information)）。90% 係我判斷，搵唔到其他工具嘅數對照。 |
| Mac 計 free＋speculative＋purgeable＋檔案頁 | 同 [hostslot](https://github.com/ryusenkei-inc/hostslot)、[coreslot](https://github.com/core-slot/coreslot) 一樣嘅估法。Apple 冇文件講「活動監視器嗰個可用 RAM」點計，所以呢個係估算。 |
| Mac「辛苦緊」睇壓縮器滿咗 60% | [membrake](https://github.com/DivMode/membrake) 去到 60% 開始凍結 job；kernel 去到 98% 當記憶體用晒（[oomguard](https://github.com/trentshaines/oomguard) README）。唔用 macOS 嘅「記憶體壓力」等級，因為 membrake 同 oomguard 都量到部 Mac 狂 swap 嗰陣佢仲顯示正常。 |
| 就爆門檻大約係總 RAM 嘅 13% 同 7% | 我部手提 11 月 7 號起用緊嘅數（30 GB 機用 4 GB 同 2 GB，由我之前一個管瀏覽器記憶體嘅工具搬過嚟），按比例套落其他機。判斷，冇 benchmark 過。 |

**幾時可以開 job**

| ramroom 做咩 | 根據 |
|---|---|
| 睇剩幾多 RAM 決定開唔開，唔用「最多 N 個 job」 | 我讀過嘅系統冇一個用 job 數量管記憶體：Borg、Kubernetes、Slurm、hostslot、coreslot。Slurm 文件講 [backfill](https://slurm.schedmd.com/sched_config.html)：死跟次序 "typically results in significantly lower system utilization"。 |
| 後面嘅 job 唔拖慢排頭嗰個預計開始嘅時間，先可以插隊 | ramroom 先計排頭嗰個預計幾時開得（行緊嘅 job 當佢哋行到同類最近 20 次最長嗰次咁耐先完）。後面嘅 job 放得落，又喺嗰個時間之前做完，或者到嗰陣仍然留夠位畀排頭，先可以早開。計唔到時間嘅話，淨係 2 GB 或以下、又留夠位畀排頭嘅先可以插。排頭等咗 20 分鐘之後就冇人可以插（256 MB 或以下嘅快線除外）。即係 Slurm 嘅 EASY backfill：只有 "if doing so does not delay the expected start time of any higher priority jobs" 先開低優先嘅 job。20 分鐘跟 clearway 嘅 `head_max_wait`，係判斷。 |
| 預留同類 job 最近 20 次峰值嘅第 90 百分位 | coreslot 一樣做法（最近 20 次嘅 p90）。百分位用 [nearest-rank](https://en.wikipedia.org/wiki/Percentile#The_nearest-rank_method)，所以預留嘅一定係真係出現過嘅峰值。 |
| 行咗 10 分鐘之後，預留跟返 job 最近嘅峰值；用多過預留即刻加 | Google Borg 論文（[Verma 等，EuroSys 2015](https://research.google/pubs/large-scale-cluster-management-at-google-with-borg/)，§5.5）："after 300 s, to allow for startup transients, it decays slowly towards the actual usage plus a safety margin. The reservation is rapidly increased if the usage exceeds it." |
| `--mem` 只係排隊用嘅估計，唔係上限 | 自己報嘅數成日唔準：[Quasar](http://csl.stanford.edu/~christos/publications/2014.quasar.asplos.pdf)（ASPLOS 2014）睇嘅生產集群入面，"most workloads (70%) overestimate reservations by up to 10x, while many (20%) underestimate reservations by up to 5x"（圖係 CPU，"similar for memory"）。我自己嘅紀錄：舊 Python 版用「過去峰值 × 1.5」做上限，殺咗 300 個超上限嘅 job，其中 135 個上限低過 300 MB（`analysis/上限殺細job.py`）。 |

**RAM 就爆嗰陣**

| ramroom 做咩 | 根據 |
|---|---|
| 每個 job 冇硬上限；唔夠位先停「用多過預留最多」嗰個 | Google [Autopilot](https://dl.acm.org/doi/10.1145/3342195.3387524)（EuroSys 2020）：軟上限嘅 task "is permitted to claim more memory than its limit, but if the overall RAM utilization on a machine is too high, the Borglet starts to kill tasks that are over their limit"。軟上限嘅相對 OOM 率係每 task-day 0.019，硬上限係 0.069。Kubernetes [node-pressure eviction](https://kubernetes.io/docs/concepts/scheduling-eviction/node-pressure-eviction/) 先趕 "where the usage exceeds requests" 嘅 pod。Borg：超過上限嘅 task "will be the first to be preempted if resources are needed"。 |
| 按類別排停嘅次序，最唔肉赤嘅先 | Borg（§5.5、§6.2）殺 "non-prod tasks, never prod ones"，部機唔夠位嗰陣 "the Borglet immediately terminates tasks, from lowest to highest priority"。Kubernetes 分三級 QoS 都係同一個道理。Google [2019 年 Borg 數據研究](https://www.cs.cmu.edu/~harchol/Papers/EuroSys20.pdf)發現 "the top 1% of jobs consume over 99% of resources"，所以日常細指令直接行，淨係大 job 排隊。 |
| 先叫佢停（SIGTERM，畀 60 秒存檔），唔停先強制 | earlyoom 一樣：先 SIGTERM，記憶體再跌先 SIGKILL（[README](https://github.com/rfjakob/earlyoom)）。Windows 要叫一組程序停只可以用 Ctrl+Break：微軟 [GenerateConsoleCtrlEvent](https://learn.microsoft.com/en-us/windows/console/generateconsolectrlevent) 寫明 Ctrl+C "cannot be limited to a specific process group"。 |
| 話畀 kernel 知先殺邊個（Linux）：可以先熄嘅程式 1000、idle session 800、ramroom job 500 至 600、失控 1000 | Kernel 文件（[proc.rst](https://docs.kernel.org/filesystems/proc.html)，oom_score_adj）："The value of /proc/<pid>/oom_score_adj is added to the badness score before it is used to determine which task to kill"，範圍 -1000 至 +1000。失控調到 1000 係因為 11 月 23 號我部手提：kernel 先殺咗一個 idle Claude session（調咗 800，用緊 318 MB），冇殺搞到 RAM 唔夠嗰個 19 GB 程序（冇人調過），跟住殺咗一個無辜嘅 ramroom job，過咗 79 秒先輪到真兇（`journalctl -k`）。 |
| 成棵程序樹一齊計 | Linux cgroup v2（[cgroup-v2.rst](https://docs.kernel.org/admin-guide/cgroup-v2.html)）：`memory.current`、`memory.peak` 計埋 "the cgroup and its descendants"。job 喺 `systemd-run --user --scope` 入面行。Windows Job Object 記住 "the peak memory usage of all processes currently associated with the job"（[文件](https://learn.microsoft.com/en-us/windows/win32/api/winnt/ns-winnt-jobobject_extended_limit_information)）。Mac 兩樣都冇，所以用 process group，同 hostslot、coreslot 一樣。 |
| job 唔准用 swap（Linux，`MemorySwapMax=0`） | systemd 用佢設 cgroup 嘅 `memory.swap.max`（[systemd.resource-control](https://www.freedesktop.org/software/systemd/man/latest/systemd.resource-control.html)）。11 月 17 號吃過虧：部手提得 2 GB swap，一個用多咗嘅 job 溜咗落 swap，拖慢成部機，又冇被停。 |
| 知道 job 係咪俾 kernel 殺 | Exit code 137：Bash 遇到程序俾第 N 號訊號殺，會報 128+N（[手冊](https://www.gnu.org/software/bash/manual/html_node/Exit-Status.html)），SIGKILL 係 9。Windows 對應嘅紀錄係 Event ID 2004，"Windows successfully diagnosed a low virtual memory condition"（[微軟](https://learn.microsoft.com/en-us/troubleshoot/windows-server/performance/troubleshoot-application-service-memory-leaks)）。 |

**失控 job**

| ramroom 做咩 | 根據 |
|---|---|
| 睇 job 升得幾快，唔淨係睇幾大 | 其他工具各有做法：[oomph](https://github.com/AVGVSTVS96/oomph) 會暫停過咗 1 GB 又每分鐘升多過 200 MB 嘅 job；[agent-jobq](https://github.com/AmirrezaYousefzadeh/agent-jobq) 凍結 "the job that grew fastest in the last 5 min if it holds more than 20 GB"；Meta 嘅 [oomd](https://github.com/facebookincubator/oomd) 先按大細排，再按增長排（而家用量除以衰減平均，最少 1.25 倍）；oomguard 用 "the last 10 s fill rate" 估幾時爆。 |
| 三樣同時成立先當失控：連續 3 分鐘每分鐘都升、總共升咗最少 1 GB、照呢個速度 10 分鐘內食晒剩低嘅 RAM | 淨係睇速度分唔到失控同正常大 job。我部手提 26,640 個正常 job（2026 年 11 月 27 號計），用過 1 GB 以上嘅 job 中位數每分鐘升 1.1 GB（`analysis/失控門檻.py`）。限制：紀錄淨係有每個 job 嘅峰值同行咗幾耐，所以呢個係平均數，唔係逐秒嘅升速。3 分鐘、1 GB、10 分鐘係我判斷，未用真失控個案驗證過，所以預設淨係記低，唔出手。 |
| 連 AI session 直接開、冇經 ramroom 嘅程序都睇 | 11 月 23 號嗰個 19 GB 程序係一個 Claude session 直接開，冇經 ramroom。而家 ramroom 每 5 秒都會睇埋所有由 Claude 或者 Codex 開出嚟嘅程序。 |
| 暫停，唔殺（Linux、Mac） | oomph、memguard、membrake 都用 SIGSTOP 暫停；agent-jobq 用 cgroup freezer。暫停會停止佢再升，但佢用緊嘅記憶體冇還返，所以部機真係危險嗰陣 ramroom 照樣會停暫停咗嘅 job。 |

**Session、瀏覽器、通知**

| ramroom 做咩 | 根據 |
|---|---|
| 熄 idle Claude session，之後連對話救返 | Claude Code 嘅 [`--resume <id>`](https://code.claude.com/docs/en/cli-reference) 用 ID 開返一個 session；[`CLAUDE_CODE_SESSION_ID`](https://code.claude.com/docs/en/env-vars) 話畀每條指令知係邊個 session 開佢。我部手提每熄一個 idle session 中位數還返 337 MB。邊啲 session 開緊係讀 `~/.claude/sessions/`，呢個格式冇官方文件。 |
| 靠啟動參數認 AI 開嘅瀏覽器 | 讀過每個工具嘅原始碼：[Puppeteer](https://github.com/puppeteer/puppeteer/blob/main/packages/puppeteer-core/src/node/ChromeLauncher.ts) 會加 `--enable-automation` 同 `--remote-debugging-pipe` 或 `--remote-debugging-port`；[chromedriver](https://chromium.googlesource.com/chromium/src/+/refs/heads/main/chrome/test/chromedriver/chrome_launcher.cc) 加 `enable-automation` 同 `remote-debugging-port`；[Playwright](https://github.com/microsoft/playwright/blob/main/packages/playwright-core/src/server/chromium/chromium.ts) 加 `--remote-debugging-pipe`。你自己開嘅瀏覽器一個都冇。 |
| 通知直接入開 job 嗰個 session | Claude Code [plugin monitor](https://code.claude.com/docs/en/plugins-reference)："A monitor is a shell command that runs in the background for the whole session. What it prints reaches Claude as notifications"。Claude Code 標住 monitor 係實驗功能。 |

## 同類工具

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

## 常見問題

### 同時開幾個 Claude Code session，點樣唔俾佢哋搞冧部機？

裝插件，等 Claude 經 `ramroom run` 行大指令。咁啲 job 就會等位，唔會一齊湧入去；如果記憶體都係就快唔夠，ramroom 會喺 kernel 出手之前，照你揀嘅次序騰位。

### ramroom 會唔會限制一個 job 用幾多記憶體？

唔會。`--mem` 只係決定 job 幾時可以開。job 用多過佢講嘅都得，ramroom 會留意到，記低新嘅峰值下次用；如果部機去到危險，呢個 job 就照停嘢次序排。

### 佢會唔會熄咗我個 browser 或者編輯器？

你自己開嘅唔會。預設除咗 ramroom 自己嘅 job，佢只可能熄兩樣嘢：AI 控制嘅 browser（靠自動化啟動參數認）同 idle 嘅 Claude Code session（救得返）。其他嘢要你登記咗先會郁。

### 俾 ramroom 停咗嘅 job 會點？

佢會收到 SIGTERM（Windows 係 Ctrl+Break），有 60 秒存檔。用 `--checkpoint --restart` 開嘅，有位之後會自己再排隊接住做。冇用嘅，通知會講下次開要用幾多 `--mem`。

### Codex 或者其他 agent 用唔用得？

排隊同停嘢用得，任何指令都可以經 `ramroom run` 行。熄同救返 idle session、通知直接送入 session，暫時淨係 Claude Code 先有。

## 現況

0.1.0。Go 版喺 Linux（有同冇 systemd）、Windows 同 Mac 都過咗測試同端到端檢查，取代咗由 2026 年 11 月 16 號起喺我手提行緊嘅 Python 版。可能仲有啲粗糙嘅地方，歡迎開 issue。

## 授權

MIT
