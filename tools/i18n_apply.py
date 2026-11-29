"""One-off: wrap every Cantonese string literal in msg.T(yue, en). Re-runnable: skips literals already wrapped.
Checks that both versions use the same printf verbs in the same order."""
import re, sys, pathlib
EN = {
"讀唔到 RAM：": "cannot read memory: ",
"快線都唔夠位：可用 %.0fMB − 呢個 job %.0fMB，要留 ≥%.0fMB": "no room even in the fast lane: %.0f MB free − this job %.0f MB, must keep ≥%.0f MB",
"%s 已經滿：剩 %.0fMB − 呢個 job %.0fMB": "%s is full: %.0f MB left − this job %.0f MB",
"ramroom daemon 正喺度停嘢（危險狀態）": "the ramroom daemon is stopping things (memory is in danger)",
"RAM 唔夠：可用 %.0fMB − 行緊嘅 job 預留 %.0fMB − 呢個 job %.0fMB = %.0fMB，要留 ≥%.0fMB": "not enough RAM: %.0f MB free − %.0f MB reserved by running jobs − this job %.0f MB = %.0f MB, must keep ≥%.0f MB",
"%s 位唔夠：上限剩 %.0fMB − 預留 %.0fMB − 呢個 job %.0fMB": "not enough room in %s: %.0f MB left under its limit − %.0f MB reserved − this job %.0f MB",
"記憶體壓力高：%s=%.1f ≥ %.0f": "memory pressure is high: %s=%.1f ≥ %.0f",
"前面仲有人排緊（呢個 job 要 %.0fMB，大過插隊上限 %.0fMB）": "others are ahead in the queue (this job needs %.0f MB, more than the %.0f MB that may skip ahead)",
"前面有優先嘅 job 排緊（human／重開），唔插隊": "a higher-priority job (a person's, or a restart) is ahead; not skipping it",
"冇指令。用法：ramroom run [--mem 3G] -- <cmd...>": "no command. Usage: ramroom run [--mem 3G] -- <cmd...>",
"ramroom 未設定。叫你個 AI 跟 ramroom skill 問你幾條問題，或者自己行 `ramroom setup`（spec：未設定唔開 job）。": "ramroom is not set up yet. Ask your AI to go through the ramroom skill's setup questions with you, or run `ramroom setup`. No job starts until then.",
"提醒：呢個 job 冇 --checkpoint。RAM 唔夠要停佢嗰陣，佢會由頭再嚟；長 job 請寫 checkpoint，再加 --checkpoint --restart。": "note: this job has no --checkpoint. If ramroom has to stop it for lack of RAM, it starts over. For long jobs, save progress on SIGTERM and add --checkpoint --restart.",
"%s 因為 RAM 唔夠被 ramroom 停咗（%s），排返隊頭，有位自動重開。": "%s was stopped by ramroom for lack of RAM (%s); queued again at the front, it restarts when there is room.",
"RAM 唔夠，ramroom 停咗呢個 job（%s）；有 --restart，已經排返隊頭，有位自動重開。": "ramroom stopped this job for lack of RAM (%s). It has --restart, so it is queued again at the front and restarts when there is room.",
"%s 因為 RAM 唔夠被 ramroom 停咗（%s）。": "%s was stopped by ramroom for lack of RAM (%s).",
"RAM 唔夠，ramroom 停咗呢個 job（%s）；冇 --restart，唔會自動重開。": "ramroom stopped this job for lack of RAM (%s). It has no --restart, so it will not restart by itself.",
"完咗，exit %d，用咗 %.1f 分鐘，最高 %.0fMB。log：%s": "finished: exit %d after %.1f min, peak %.0f MB. Log: %s",
"開唔到背景 job：%v": "could not start the background job: %v",
"注意：冇 CLAUDE_CODE_SESSION_ID，job 完咗冇 session 收通知；用 `ramroom status` 睇。": "note: no CLAUDE_CODE_SESSION_ID, so no session will be told when the job ends; see `ramroom status`.",
"排唔到隊：%v": "could not join the queue: %v",
"攞唔到鎖：%v": "could not take the lock: %v",
"寫唔到 running 紀錄：%v": "could not record the running job: %v",
"等咗 %.0f 秒，而家開始：%s": "waited %.0f s, starting now: %s",
"排咗 %.0f 秒，而家開始。": "waited %.0f s in the queue, starting now.",
"排緊隊（第 %d 位）%s：%s": "queued (#%d) %s: %s",
"排緊隊（第 %d 位）：%s": "queued (#%d): %s",
"等咗 %.0f 秒都未有位，放棄（exit %d）：%s": "no room after %.0f s, giving up (exit %d): %s",
"開唔到指令 %q：%v": "cannot start %q: %v",
"%s 喺 %s 冇位嗰陣俾 kernel 殺咗（用到大約 %.0fMB）。": "%s was killed by the kernel when %s ran out of room (it used about %.0f MB).",
"冇 --restart": "no --restart",
"已經俾 kernel 殺咗 %d 次（最多自動重開 %d 次）": "killed by the kernel %d times (restarts at most %d times)",
"佢用到 %.0fMB，超過呢部機做得到嘅 %.0fMB": "it used %.0f MB, more than this machine can give (%.0f MB)",
"⚠️ 呢個 job 冇講有存進度（冇 --checkpoint），重開會由頭開始。": "⚠️ this job does not say it saves progress (no --checkpoint), so a restart begins from scratch.",
"用 %.0fMB 排返隊頭，夠位自動重開（第 %d/%d 次）。%s": "queued again at the front with %.0f MB; restarts when there is room (%d/%d). %s",
"ramroom 已經自動用 %.0fMB 排返隊頭，夠位就重開（第 %d/%d 次）。": "ramroom queued it again at the front with %.0f MB; it restarts when there is room (%d/%d).",
"唔再自動重開：%s。要再跑就用 --mem %.0fM。%s": "not restarting it: %s. To run it again use --mem %.0fM. %s",
"ramroom 冇自動重開：%s。要再跑請用 `ramroom run --mem %.0fM ...`。": "ramroom did not restart it: %s. To run it again: `ramroom run --mem %.0fM ...`.",
"俾 kernel 殺咗（用到大約 %.0fMB，exit %d）。%s %s": "killed by the kernel (it used about %.0f MB, exit %d). %s %s",
"ramroom: 開唔到指令 ": "ramroom: cannot start ",
"%.0f 秒內一路升咗 %.0fMB，而家每分鐘升 %.0fMB，照咁 %.1f 分鐘食晒可用嘅 %.0fMB": "grew %.0f s straight by %.0f MB, now %.0f MB per minute; at this rate the free %.0f MB is gone in %.1f min",
"idle 得 %.0f 分鐘（< %.0f）": "idle for only %.0f min (< %.0f)",
"%.0f 分鐘前先有人同佢講過嘢（< %.0f）": "someone talked to it %.0f min ago (< %.0f)",
"%.0f 分鐘前仲有 session 之間嘅訊息（< %.0f）": "a message between sessions %.0f min ago (< %.0f)",
"揸住嘢：": "still running: ",
"啱啱開咗 %.1f 分鐘（< %g）": "started %.1f min ago (< %g)",
"%.1f 分鐘前仲有人用（< %g）": "used %.1f min ago (< %g)",
"（用家登記：就爆先停）": " (registered by the user: stop first)",
"失控（%s），owner %s": "runaway (%s), owner %s",
"RAM 唔夠，失控 job 排第一": "not enough RAM; runaway jobs go first",
"%.0f 分鐘冇人同佢講嘢，idle %.0f 分鐘，%.0fMB": "nobody talked to it for %.0f min, idle %.0f min, %.0f MB",
"（唔係經 ramroom 開）": "(not started through ramroom)",
"用多過自己預留最多（多咗 %.0fMB），用緊 %.0fMB，owner %s": "most over its own reservation (by %.0f MB), using %.0f MB, owner %s",
"：": ": ",
"RAM 唔夠（": "not enough RAM (",
"）": ")",
"呢個 job 好似失控：%s。就爆嗰陣佢會第一個被停。要停佢：`ramroom stop %s`。": "this job looks like a runaway: %s. If memory runs out it is stopped first. To stop it now: `ramroom stop %s`.",
"可用 RAM 跌到 %.0fMB，ramroom 凍結咗呢個失控 job（冇殺，記憶體仲喺度）。`ramroom thaw %s` 繼續，`ramroom stop %s` 停。": "free RAM fell to %.0f MB, so ramroom paused this runaway job (not killed; its memory is kept). `ramroom thaw %s` continues it, `ramroom stop %s` ends it.",
"收晒登記咗嘅程式＋idle session 都唔夠位，唔停任何嘢": "registered programs and idle sessions together would not make room; stopping nothing",
"冇登記咗嘅程式／idle session 可以收": "no registered program or idle session to free",
"後段斜率 %.2f ÷ 前段 %.2f = %.2f > %g": "late slope %.2f ÷ early slope %.2f = %.2f > %g",
"前段斜率 ≤ 0，後段斜率推到 %g 會加 %.0fMB，> 最後峰值 10%%": "early slope ≤ 0; the late slope adds %.0fMB by %g, > 10%% of the last peak",
"最後兩點斜率（推唔準，偏保守）": "slope of the last two points (unreliable, on the high side)",
"直線擬合": "straight-line fit",
"ramroom estimate：指令入面要有 {n}（代表數據量），例如 -- python3 job.py --limit {n}": "ramroom estimate: the command must contain {n} (the data size), e.g. -- python3 job.py --limit {n}",
"ramroom estimate：--sizes 要係逗號分隔嘅數字，收到 %q\\n": "ramroom estimate: --sizes must be comma-separated numbers, got %q\\n",
"ramroom estimate：最少要 3 個唔同 size，先睇得出係咪直線": "ramroom estimate: needs at least 3 different sizes to tell whether growth is linear",
"ramroom estimate：試跑 n=%s …\\n": "ramroom estimate: trial run n=%s …\\n",
"ramroom estimate：n=%s 試跑失敗（%v），停。\\n": "ramroom estimate: trial n=%s failed (%v), stopping.\\n",
"ramroom estimate：n=%s 峰值量唔到（被殺或者開唔到），停。\\n": "ramroom estimate: no peak for n=%s (killed or did not start), stopping.\\n",
"  n=%8s  峰值 %7.0fMB\\n": "  n=%8s  peak %7.0f MB\\n",
"\\n推算 n=%g：大約 %.0fMB（%s；峰值 ≈ %.0f + %.3f × n）\\n": "\\nestimate for n=%g: about %.0f MB (%s; peak ≈ %.0f + %.3f × n)\\n",
"⚠️ 推唔準：RAM 隨數據量加速上升（%s）。用咗偏保守嘅估計，正式跑最好加 --checkpoint --restart。\\n": "⚠️ unreliable: RAM grows faster than the data (%s). This is a high estimate; run the real job with --checkpoint --restart.\\n",
"建議：ramroom run --mem %.0fM --label %s ...（--mem 只用嚟排隊，唔係上限）\\n": "suggested: ramroom run --mem %.0fM --label %s ... (--mem is only used for queueing, it is not a limit)\\n",
"ramroom setup: 舊設定檔讀唔到（%v）。修好或者刪咗佢先。\\n": "ramroom setup: the existing config file is broken (%v). Fix or remove it first.\\n",
"ramroom setup：冇終端機可以問問題。叫你個 AI 問你之後用參數行，或者用 --defaults。": "ramroom setup: no terminal to ask questions on. Have your AI ask you and pass the answers as flags, or use --defaults.",
"ramroom setup: --runaway 要係 observe 或者 act": "ramroom setup: --runaway must be observe or act",
"ramroom setup: 寫咗但讀返出錯：": "ramroom setup: written, but reading it back failed:",
"ramroom setup: 自動開 daemon 裝唔到：": "ramroom setup: could not install the daemon autostart:",
"ramroom 設定寫咗：%s\\n": "ramroom settings written: %s\\n",
"  開新 job 要留 %.0f MB 可用；低過 %.0f MB 即刻停嘢\\n": "  new jobs start only if %.0f MB stays free; below %.0f MB ramroom stops things at once\\n",
"  就爆時先停嘅程式：冇": "  programs to stop first when RAM runs out: none",
"淨係就爆": "only when RAM is about to run out",
"就爆，或者有 job 排隊太耐而佢冇人用緊": "when RAM is about to run out, or a job has waited long and it is not in use",
"  就爆時先停：%s（%s；%s）\\n": "  stop first: %s (%s; %s)\\n",
"  收最耐冇人傾嘅 idle Claude session：%v（`ramroom resume` 救返：%v）\\n": "  close the idle Claude session nobody talked to longest: %v (`ramroom resume` reopens: %v)\\n",
"  失控 job：%s\\n": "  runaway jobs: %s\\n",
"  日常工作資料夾：%s\\n": "  everyday-work folders: %s\\n",
"ramroom setup：五條問題，直接 Enter 用預設。": "ramroom setup: five questions; press Enter for the default.",
"\\n1. RAM 就爆嗰陣，有冇程式想 ramroom 停咗先？停咗嘅程式入面未儲存嘅嘢會冇咗（例如瀏覽器填緊嘅表格）。": "\\n1. When RAM is about to run out, should ramroom stop some programs first? Anything unsaved in a stopped program is lost (for example a half-filled form in a browser).",
"   程式名（上面清單入面嘅名；Enter = 冇／完）": "   program name (as in the list above; Enter = none / done)",
"   淨係就爆先停（danger），定排隊太耐而佢冇人用緊都可以停（queue）？": "   only when RAM is about to run out (danger), or also when a job waited long and it is not in use (queue)?",
"2. 就爆嗰陣收最耐冇人傾嘅 idle Claude session？之後 `ramroom resume` 救返，對話唔會冇 (y/n)": "2. When RAM runs out, close the idle Claude session nobody talked to longest? `ramroom resume` reopens it with its conversation (y/n)",
"3. 登入時自動開 daemon？（唔開都得，用到 ramroom 會自動開）(y/n)": "3. Start the daemon at login? (Without it, the daemon starts the first time ramroom is used) (y/n)",
"4. 有冇資料夾入面嘅 job 要排先（日常工作）？（Enter = 冇／完）": "4. A folder whose jobs should go first (everyday work)? (Enter = none / done)",
"5. 失控 job：淨係記錄（observe），定通知＋就爆排第一個停（act）？": "5. Runaway jobs: only log them (observe), or tell the session and stop them first (act)?",
"%s 已經存在而且唔係 ramroom setup 寫嘅，唔覆蓋": "%s already exists and was not written by ramroom setup; not overwriting it",
"  已裝 systemd user service：": "  installed systemd user service:",
"  已裝 LaunchAgent：": "  installed LaunchAgent:",
"  已加工作排程器「登入時開」：ramroom": "  added Task Scheduler task \"at logon\": ramroom",
"呢個平台未支援自動開": "autostart is not supported on this platform",
"ramroom: 未設定，daemon 唔開（行 `ramroom setup`）": "ramroom: not set up, so the daemon does not start (run `ramroom setup`)",
"%.0f分": "%.0fm",
"%.1f鐘": "%.1fh",
"%.1f日": "%.1fd",
"RAM：可用 %.1f GB／總共 %.1f GB｜swap 剩 %.1f GB｜%s %.1f｜開新 job 要留 ≥%.1f GB（%s）\\n": "RAM: %.1f GB free / %.1f GB | swap free %.1f GB | %s %.1f | new jobs keep ≥%.1f GB free (%s)\\n",
"⚠ ramroom 未設定：%s 唔存在。行 `ramroom setup`（或者叫你個 AI 跟 ramroom skill 問你）。\\n": "⚠ ramroom is not set up: %s does not exist. Run `ramroom setup` (or ask your AI to go through the ramroom skill's setup).\\n",
"⚠ ramroom daemon 冇行緊（或者超過 10 秒冇更新）：就爆嗰陣冇人按次序停嘢。": "⚠ the ramroom daemon is not running (or silent for 10 s): nothing will stop things in order if RAM runs out.",
"daemon：🔴 危險，停緊嘢": "daemon: 🔴 danger, stopping things",
"daemon：🟢 正常": "daemon: 🟢 normal",
"\\n經 ramroom 行緊嘅 job：%d 個\\n": "\\njobs running through ramroom: %d\\n",
"背景 ": "background ",
"  %-10s %-22.22s %-28.28s 用緊 %6.0fMB／預留 %6.0fMB  行咗 %s %s\\n": "  %-10s %-22.22s %-28.28s using %6.0f MB / reserved %6.0f MB  for %s %s\\n",
"\\n排緊隊：%d 個\\n": "\\nqueued: %d\\n",
"  %d. %-22.22s %-28.28s 要 %.0fMB  等咗 %s\\n": "  %d. %-22.22s %-28.28s needs %.0f MB  waiting %s\\n",
"\\n%s 入面其他 unit（唔係經 ramroom 開）：%d 個\\n": "\\nother units in %s (not started through ramroom): %d\\n",
"\\n失控 job：": "\\nrunaway jobs:",
"\\n被 ramroom 收咗、未救返嘅 Claude session：%d 個（`ramroom resume <名>` 救返）\\n": "\\nClaude sessions ramroom closed, not reopened yet: %d (`ramroom resume <name>` reopens)\\n",
"  %-30.30s 收咗 %s 前，原因：%.60s\\n": "  %-30.30s closed %s ago: %.60s\\n",
"\\n最近 24 小時嘅背景 job 通知：": "\\nbackground job notices, last 24 h:",
"\\n最近停過：": "\\nrecently stopped:",
"最食 RAM 嘅程式（同名 process 加埋）：": "programs using the most RAM (processes with the same name added up):",
"  %-30.30s %7.0f MB  (%d 個 process)\\n": "  %-30.30s %7.0f MB  (%d processes)\\n",
"ramroom watch: 認唔到係邊個 Claude session（冇 CLAUDE_CODE_SESSION_ID，parent 都唔係 claude）": "ramroom watch: cannot tell which Claude session this is (no CLAUDE_CODE_SESSION_ID, and no claude parent process)",
"用法：ramroom %s <job-id>\\n": "usage: ramroom %s <job-id>\\n",
"ramroom: 搵唔到行緊嘅 job %q，或者唔止一個 job 對得上（用完整 id；`ramroom status` 睇）\\n": "ramroom: no running job %q, or more than one matches (use the full id; see `ramroom status`)\\n",
"已解凍 %s（%s）\\n": "thawed %s (%s)\\n",
"ramroom stop（人手）": "ramroom stop (by hand)",
"已叫 %s（%s）停；%d 秒內未停會硬停。\\n": "asked %s (%s) to stop; it is killed if still running after %d s.\\n",
"%-28s %-6s %7s %7s %7s  可唔可以收\\n": "%-28s %-6s %7s %7s %7s  may ramroom close it\\n",
"狀態": "status",
"冇傾": "no talk",
"✅ 可以": "✅ yes",
"用法：ramroom reap <name> [--force]": "usage: ramroom reap <name> [--force]",
"唔收：%s（真係要收就加 --force）\\n": "not closing it: %s (add --force to close it anyway)\\n",
"手動 ramroom reap（by ": "ramroom reap by hand (by ",
"已收 %s（pid %d）。`ramroom resume %s` 可以救返。\\n": "closed %s (pid %d). `ramroom resume %s` reopens it.\\n",
"搵唔到 session %q\\n": "no session %q\\n",
"ramroom: 設定入面 resume = false": "ramroom: resume = false in the settings",
"要講名，或者 --all": "give a name, or --all",
"冇需要救返嘅 session。": "no session to reopen.",
"開唔到新視窗（%v）。自己喺終端機打：\\n  %s\\n": "could not open a new window (%v). Run this in a terminal:\\n  %s\\n",
"已喺 %s 救返 %s\\n": "reopened %s in %s\\n",
}
# verb order differs on purpose in two English texts; map index order explicitly
VERB = re.compile(r'%[-+ #0]*\d*(?:\.\d+)?[a-zA-Z%]')
SPECIAL = {
 "%.0f 秒內一路升咗 %.0fMB，而家每分鐘升 %.0fMB，照咁 %.1f 分鐘食晒可用嘅 %.0fMB",
 "前段斜率 ≤ 0，後段斜率推到 %g 會加 %.0fMB，> 最後峰值 10%%",
 "已喺 %s 救返 %s\\n",
}
lit = re.compile(r'"((?:[^"\\]|\\.)*[一-鿿（）：，。？！／｜“”「」](?:[^"\\]|\\.)*)"')
bad = []
for f in sys.argv[1:]:
    p = pathlib.Path(f)
    src = p.read_text()
    out = []
    changed = False
    for line in src.splitlines(keepends=True):
        if line.lstrip().startswith("//"):
            out.append(line); continue
        def sub(m):
            global changed
            start = m.start()
            if line[max(0, start-6):start].endswith("msg.T("):
                return m.group(0)
            prefix = line[:start]
            if re.search(r'msg\.T\("(?:[^"\\]|\\.)*",\s*$', prefix):
                return m.group(0)   # the English half of an existing pair
            y = m.group(1)
            if y not in EN:
                bad.append((f, y)); return m.group(0)
            e = EN[y]
            if y not in SPECIAL and VERB.findall(y) != VERB.findall(e):
                bad.append((f, "VERBS " + y)); return m.group(0)
            return 'msg.T("%s", "%s")' % (y, e.replace('"', '\\"') if '\\"' not in e else e)
        new = lit.sub(sub, line)
        if new != line: changed = True
        out.append(new)
    if changed:
        s = "".join(out)
        if '"github.com/mcpware/ramroom/internal/msg"' not in s:
            s = s.replace('import (\n', 'import (\n\t"github.com/mcpware/ramroom/internal/msg"\n', 1)
        p.write_text(s)
for b in bad: print("UNMAPPED", b)
