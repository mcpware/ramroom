# 設計嘅根據

[← README](../README.zh-HK.md) · [English](design-sources.md)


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
