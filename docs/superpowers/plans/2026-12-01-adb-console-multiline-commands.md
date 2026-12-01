# 「ADB 命令」控制台：`\` 续行的多行命令与历史兼容 实现计划

> **面向 AI 代理的工作者：** 必需子技能：使用 subagent-driven-development（推荐）或 executing-plans 逐任务实现此计划。步骤使用复选框（`- [ ]`）语法来跟踪进度。

**目标：** 在设备页「终端 › ADB 命令」控制台里，粘进一条用行尾 `\` 拼接的多行命令（如 `curl` 带十来个 `--header`）时，它作为**一条**命令执行，而不是逐行报 `adb.exe: unknown command --header`；同时 `shell` 之后的引号、通配符、重定向原样交给设备端 shell，↑/↓ 历史仍然是一条逻辑命令一条记录、翻回去时整块换掉。

**架构：** 三处改动，方向一致——「一条命令在哪里成形」这件事收进一层：

1. **输入层（`lineConsole`）**把物理行合成为逻辑行：行尾未转义的 `\` = 续行，续行时不执行、不入历史，改用 `> ` 提示符；完成时把拼接后的整行交给 `onLine`。历史上的「一条」就是这条逻辑行，重画时按「续行块 + 当前行」的总行数擦除。
2. **解析层（新文件 `consoleargs.go` 的纯函数）**把一行变成 adb 的 argv：`shell` 之后**整段原文一个参数**（设备端还要再解析一遍）；其余子命令按引号切词；引号没闭合就报错而不是猜。
3. **提示层**：首词不是 adb 子命令且命令失败时补一句「设备上的命令要写在 shell 后面」，因为绝大多数人（包括本计划的需求来源）会直接粘 `curl …` 而忘了 `shell`。

**技术栈：** Go（纯，无 cgo）；`internal/app/terminal.go` 的 `lineConsole`（内存 `io.ReadWriteCloser`，喂给 mygo 的 `terminal`）；`internal/core` 的 `Manager.RunADB`（任务机制：目标双校验、超时、脱敏、进历史库）。

**规格：** 本文档 §1（用户可见行为，逐字文案）、§2（现状与根因）、§3（决定 D1–D7）、§4（文件结构）。执行前把 §3 读一遍——D3/D5/D7 都可以被推翻，但要先推翻再写代码。

## 全局约束

- 沿用 `AGENTS.md`：纯 Go 无 cgo；`internal/core` 不 import `internal/app`；**不许 `exec.Command`**（控制台走 `Manager.RunADB`，不自己起进程）；持有 `m.mu` 时不做 I/O。本计划不改 core 的任务机制。
- 只动「ADB 命令」模式（`ConsoleADB` / `lineConsole`）。**「设备 Shell」不动**：那是真 `adb shell`，多行、历史、补全都归设备端的行编辑器（`docs/ui-and-console.md` §5.5）。
- TDD 顺序不可跳：写测试 → 跑一次看到 RED（原因必须是"功能缺失"，不是编译不了别的）→ 最少实现 → 跑绿 → `gofmt -w` / `go vet ./...` / `go test ./...` → commit。
- 面向用户的文案是中文、逐字断言；文案改了同步改测试。
- **每个改变用户行为的提交，同一次提交里带 `docs/CHANGELOG.md`**（今天已有 `## 2026-12-01` 就追加，没有就在最上面新建一节）。
- 分支 `feat/adb-console-multiline`；提交前缀 `feat:` / `fix:` / `test:` / `docs:`。
- 测试基础设施用现成的，不要再造：`internal/app/consolehistory_test.go` 的 `typed` / `drainLines`，`internal/app/terminal_test.go` 的 `readConsole`，`internal/app/app_test.go` 的 `newRunnerViewModel`（它返回 `runner.commandLog`，里面是 `adb -s <serial> …` 拼好的整行）。
- 控制台的行为测试**不需要**真终端库：`lineConsole` 是纯内存对象，直接 `Write` 字节即可（`newTerminal` 那一层已经被 `TestConsoleFallsBack…` 之外的用例绕开了）。

## 审查重点（Review Focus）

下面每一条都是"规格没写、但真实会遇到的输入"，最可能伤到用户的排在最前；每条都已经在任务里配了钉住它的测试。

1. **粘贴一条 Windows 换行（`\r\n`）的多行命令**——必须只执行一条：既不逐行执行，也不在每条后面多跑一条空命令（今天每条 `\r\n` 会变成两次回车，屏幕上一串空 `$`）。`TestADBConsoleTreatsCRLFAsOneEnter`、`TestADBConsoleRunsAPastedMultiLineCommandOnce`。
2. **续行未完成时按 ↑ / Ctrl-C**——屏幕上不能留残影，也不能把残句拼进下一条命令。`TestADBConsoleErasesTheContinuedRowsWhenRecalling`、`TestADBConsoleKeepsTheContinuedTextAsTheDraft`、`TestADBConsoleCancelDropsTheContinuedRows`。
3. **行尾是 `\\`（转义的反斜杠）、行尾有空格、空行**——不能挂住控制台等下一行，也不能把 `\` 悄悄吃掉。`TestADBConsoleRunsALineEndingInALiteralBackslash`、`TestADBConsoleRunsALineWithATrailingSpace`。
4. **Windows 本地路径 `C:\tmp\a.apk`**——反斜杠不能被当成转义符（这是"支持引号"最容易带出来的回归）。`TestSplitConsoleArgsKeepsBackslashesInAPath`。
5. **引号没闭合**——不许把半条命令发给设备，要行内说清、不执行。`TestConsoleCommandReportsAnUnclosedQuote`、`TestADBConsoleRefusesAnUnclosedQuote`。
6. **一整块不含 `\` 的多行粘贴**——仍然一行一条命令（用户没写续行就是多条），别顺手把它们合并成一条。`TestADBConsoleStillRunsEachLineWithoutAContinuation`。

---

## 1. 用户可见行为（逐字文案）

### 1.1 行尾 `\` 续行

在「ADB 命令」里输入一行并以 `\` 结尾再回车：

- 这行**不执行**，进历史这件事也先不发生；
- 屏幕换行打印续行提示符 `> `（而不是 `$ `）；
- 继续输入或粘贴下一行，回车后照同样规则处理；
- 某一行结尾没有 `\` 时，把前面所有续行拼成**一条**命令执行：`\` 与它后面的换行一起被删掉（shell 的规则），因此粘贴的 `… events' \` + 换行 + `--header …` 变成 `… events' --header …`（粘贴的 `\` 前面本来就有空格）。

判据只有一条：**行尾连续反斜杠的个数是奇数**才算续行，并把那一个 `\` 去掉；偶数（`\\`）是一个字面反斜杠，照常执行。

### 1.2 粘贴的多行文本

粘一整块（含 `\r\n` 或 `\n`）时：

- 每个换行只算**一次**回车（`\r\n` 不再变成两次）；
- 以 `\` 结尾的行按 1.1 续行，整块变成一条命令——这正是本需求要修的场景；
- 不以 `\` 结尾的行按行执行（没写续行就是多条命令）。

### 1.3 `shell` 之后原文直传设备

`shell` 是唯一"设备端还要再解析一遍"的子命令，因此它后面的**整段原文作为一个参数**交给 adb：

```
输入：shell curl --header 'DNT: 1' https://example.com/a?b=1&c=2
执行：adb -s <serial> shell "curl --header 'DNT: 1' https://example.com/a?b=1&c=2"
```

引号里的空格、通配符（`/sdcard/*.log`）、重定向（`> /sdcard/a`）都由设备端 shell 解释，本应用不插手。这与 `internal/core` 里既有的写法一致（`Args: []string{"-s", serial, "shell", script}`，脚本本来就整段一个参数）。

`shell` 后面什么都没写 → `adb shell`（交互 shell，与今天一致；控制台的超时会让它两分钟后结束）。

### 1.4 其余子命令支持引号

`pull` / `push` / `install` / `logcat` … 的参数是 adb 自己的 argv，在这里切词：

- 未加引号的空格与制表符分隔；
- `'…'` 与 `"…"` 内部全字面（引号本身不进入参数），两种引号可以出现在词中间（`a"b c"d` → `ab cd`）；
- 反斜杠**不是**转义符（见 D4），`push C:\tmp\a.apk /sdcard/` 原样保留；
- 空引号 `""` 产生一个空参数（`--header ""` 有意义）；
- 顺序与个数不变，重复的空格不产生空参数。

### 1.5 引号没闭合

在控制台里打印一行、不执行、不弹错误提示（这是打字错误，跟 `clear` 一样属于控制台自己的事）：

```
引号没有闭合：'
```

（`引号没有闭合：` + 缺配对的那个引号字符。）

### 1.6 首词不是 adb 子命令

命令执行**失败**、且首词不在 adb 子命令表里时，在 adb 自己的输出之后补一行提示（成功不提示，也不会拦截命令）：

```
提示：设备上的命令要写在 shell 后面，例如 shell curl https://example.com
```

### 1.7 历史

- 一条**逻辑命令**一条记录（续行的多行命令是一条，重复的前后两条不重复记，上限 200 条，空行不记）。
- ↑/↓ 翻到的永远是逻辑行（把续行拼好的那一行）。
- 翻历史时如果屏幕上还有续行块（`$ …\` / `> …\`），整块被擦掉，换成一行 `$ 历史命令`——不留残影。
- 从历史翻回来（↓ 到底）恢复的是**拼好的一行**（不是原来多行的形状），文字与拼接过的一致。

### 1.8 提示行与横幅文案

- 控制台上方的灰字（`consoleHint`，已连接 + ADB 命令）改为：
  `已连接 <serial> · 输入 adb 子命令，如 pull /sdcard/a.mp4 .（不用写 adb 与 -s）· 行尾的 \ 表示下一行接着写 · ↑/↓ 翻历史命令 · clear 清屏`
- 控制台横幅（`newConsole` 传给 `newLineConsole` 的字符串）改为：
  `adb 命令 · 例如 shell ls /sdcard、pull /sdcard/a.mp4 . · 设备上的命令以 shell 开头`
- 续行提示符常量 `continuationPrompt = "> "`；`$ ` 仍是 `linePrompt`。

---

## 2. 现状与根因

`internal/app/terminal.go` 的 `lineConsole.Write` 按字节处理按键，`\r` 或 `\n` 一律当作回车：

```go
case b == '\r' || b == '\n':
	line := string(s.line)
	s.line = nil
	s.rememberLocked(line)   // 每个物理行都进历史
	s.push("\r\n")
	s.onLine(line)           // 每个物理行都执行一次
```

`onLine` 是 `runADBLine`，它用 `strings.Fields(line)` 切词后 `Manager.RunADB`。于是：

1. **每条物理行都跑一次**：粘贴 `curl …\` 的多行命令 → `adb -s X curl …` / `adb -s X --header …` / …，也就是截图里那串 `adb.exe: unknown command`。
2. **`\r\n` 被算两次回车**：每行后面多跑一条空命令，屏幕上一串空 `$`。
3. **引号被 `strings.Fields` 吃掉**：`--header 'DNT: 1'` 变成 `--header`、`DNT:`、`1'` 三个参数，即使合成了一条也会发错。
4. **`shell` 后面的命令被拆散**：`shell curl --header 'DNT: 1'` → adb 用空格把它们拼回去，设备端看到的引号已经没了。

## 3. 决定（每条都可推翻，先推翻再写代码）

| # | 决定 | 代价 / 为什么不是别的 |
|---|---|---|
| **D1** | 续行在**输入层**完成（`lineConsole`），`runADBLine` 收到的永远是一条完整命令 | 解析层与输入层各管一件事：`consoleCommand` 不需要认识多行，历史天然是逻辑行。反向做法（在 `runADBLine` 里攒续行）要多一份状态、历史还得存碎片 |
| **D2** | 历史一条 = 一条逻辑命令；翻历史时整块续行一起擦掉 | 用户按 ↑ 想要的是"上一条命令"，不是"上一个物理行"。代价：`repaint` 要按「块 + 当前行」算行数（比现在多一个参数） |
| **D3** | `shell` 之后**整段原文一个参数**，不再逐词拼 | 设备端 shell 是唯一有资格解释引号/通配/重定向的地方，逐词加引号必然在某个字符上出错，而且会顺手改掉用户写的通配与重定向。代价：`shell` 之后我们不再做任何词法处理——本来也不该做。core 里既有代码就是这个形状 |
| **D4** | 反斜杠**不是**转义符（只用于行尾续行） | Windows 本地路径全是反斜杠，`push C:\tmp\a.apk` 不能被吃掉。代价：`"a\"b"` 写不出来，用户要用 `'a"b'` |
| **D5** | 引号没闭合 = 行内报错，**不做**引号跨行续行 | bash 会打印 `>` 等续行，但我们没有多行缓冲区可以编辑（回车即提交），而一个孤立撇号（`/sdcard/It's`）会让控制台静默等下一行，比报错更难解释。代价：跨行 JSON 载荷要写成行尾 `\`（可行，见 1.1） |
| **D6** | 首词不是 adb 子命令时**仍执行**，失败后补提示；不自动把它当设备命令 | 自动改名会让打错的子命令（`pul …`）跑在设备上、错误信息离用户更远；白名单外的字也可能其实是新版 adb 的子命令。代价：一次必然失败的进程往返 |
| **D7** | 子命令白名单放 `internal/core`（`IsADBSubcommand`） | adb 的 CLI 是 core 的领域（`ToolADB`、`manager_tasks` 都在这层）；app 只负责显示提示。代价：多一个小文件与一张表 |

## 4. 文件结构

| 文件 | 职责 | 动作 |
|---|---|---|
| `internal/app/consoleargs.go` | 纯函数：`splitConsoleArgs`（引号切词）、`consoleCommand`（一行 → adb argv，`shell` 特例） | 新增 |
| `internal/app/consoleargs_test.go` | 上面两个函数的行为 | 新增 |
| `internal/app/terminal.go` | `lineConsole` 的续行/CRLF/重画/历史；`runADBLine` 改用 `consoleCommand`；提示文案与 `shellHint` | 修改 |
| `internal/app/consolehistory_test.go` | 续行、粘贴、历史、草稿、Ctrl-C 的行为（`lineConsole` 层） | 修改 |
| `internal/app/consoleclear_test.go` | 续行块的重画行数（继续用 `\x1b[K` 计数断言） | 修改 |
| `internal/app/terminal_test.go` | `shell` 原文、未闭合引号、子命令提示、提示行文案 | 修改 |
| `internal/core/adbcli.go` | `IsADBSubcommand(word) bool` + 表 | 新增 |
| `internal/core/adbcli_test.go` | 表里有的、没有的 | 新增 |
| `docs/ui-and-console.md` | §5.2 提示行、§5.6 行编辑（续行/粘贴/引号/`shell`）、§10 陷阱、§12 索引 | 修改 |
| `docs/architecture.md` | §15 决策记录 +1 行（`shell` 之后整段原文的取舍） | 修改 |
| `docs/CHANGELOG.md` | 每个行为提交的条目 | 修改 |

---

## 任务 1：行尾 `\` 续行与粘贴的换行（输入层）

**文件：**
- 修改：`internal/app/terminal.go`（`lineConsole` 结构体、`Write`、`prompt`、新增 `continuesLine` / `composedLocked`，常量 `continuationPrompt`）
- 测试：`internal/app/consolehistory_test.go`

- [ ] **步骤 1：编写失败的测试**

在 `internal/app/consolehistory_test.go` 追加：

```go
func TestADBConsoleJoinsABackslashContinuedCommand(t *testing.T) {
	var ran []string
	console := newLineConsole("", func(line string) { ran = append(ran, line) })
	drainLines(t, console)

	typed(console, `shell curl https://example.com/api \`)
	typed(console, "\r")
	if len(ran) != 0 {
		t.Fatalf("a continued line ran: %v", ran)
	}
	if out := drainLines(t, console); !strings.Contains(out, "> ") {
		t.Fatalf("out = %q, want the continuation prompt", out)
	}
	typed(console, `--header 'DNT: 1'`+"\r")
	want := `shell curl https://example.com/api --header 'DNT: 1'`
	if len(ran) != 1 || ran[0] != want {
		t.Fatalf("ran = %v, want one joined command %q", ran, want)
	}
	if len(console.history) != 1 || console.history[0] != want {
		t.Fatalf("history = %v, want one entry for the joined command", console.history)
	}
}

func TestADBConsoleTreatsCRLFAsOneEnter(t *testing.T) {
	var ran []string
	console := newLineConsole("", func(line string) { ran = append(ran, line) })
	drainLines(t, console)

	typed(console, "shell ls\r\n")
	if len(ran) != 1 || ran[0] != "shell ls" {
		t.Fatalf("ran = %v, want one command: CRLF is one Enter, not two", ran)
	}
}

func TestADBConsoleRunsAPastedMultiLineCommandOnce(t *testing.T) {
	var ran []string
	console := newLineConsole("", func(line string) { ran = append(ran, line) })
	drainLines(t, console)

	// One paste, Windows line endings, every row continued with a backslash.
	typed(console, "shell curl https://example.com \\\r\n"+
		`--header 'DNT: 1' \`+"\r\n"+
		`--data-raw '{"a":"b"}'`+"\r\n")
	want := `shell curl https://example.com --header 'DNT: 1' --data-raw '{"a":"b"}'`
	if len(ran) != 1 || ran[0] != want {
		t.Fatalf("ran = %v, want the whole paste as one command %q", ran, want)
	}
}

func TestADBConsoleStillRunsEachLineWithoutAContinuation(t *testing.T) {
	var ran []string
	console := newLineConsole("", func(line string) { ran = append(ran, line) })
	drainLines(t, console)

	typed(console, "shell ls\r\nshell pwd\r\n")
	if len(ran) != 2 || ran[0] != "shell ls" || ran[1] != "shell pwd" {
		t.Fatalf("ran = %v, want one command per line without a continuation", ran)
	}
}

func TestADBConsoleRunsALineEndingInALiteralBackslash(t *testing.T) {
	var ran []string
	console := newLineConsole("", func(line string) { ran = append(ran, line) })
	drainLines(t, console)

	// `\\` is one literal backslash: the line is complete, not continued.
	typed(console, `shell echo a\\` + "\r")
	if len(ran) != 1 || ran[0] != `shell echo a\\` {
		t.Fatalf("ran = %v, want the line run as written", ran)
	}
}

func TestADBConsoleRunsALineWithATrailingSpace(t *testing.T) {
	var ran []string
	console := newLineConsole("", func(line string) { ran = append(ran, line) })
	drainLines(t, console)

	// A space after the backslash means the backslash escapes nothing here: the
	// console must not wait for another row.
	typed(console, "shell ls \\ \r")
	if len(ran) != 1 {
		t.Fatalf("ran = %v, want the line run: only a trailing backslash continues", ran)
	}
}
```

- [ ] **步骤 2：运行测试验证失败**

运行：`go test ./internal/app -run 'TestADBConsoleJoins|TestADBConsoleTreatsCRLF|TestADBConsoleRunsAPastedMultiLine|TestADBConsoleStillRunsEachLine|TestADBConsoleRunsALineEndingInALiteralBackslash|TestADBConsoleRunsALineWithATrailingSpace' -v`

预期：全 FAIL。`Joins…` 报 `ran` 里已经有多条（每条物理行都跑了）；`CRLF` 报 2 条；`PastedMultiLine` 报 3 条；`TrailingSpace` 报 2 条（续行把 `\` 吃掉了）。

- [ ] **步骤 3：实现续行**

在 `internal/app/terminal.go`：

1. 常量（`linePrompt` 旁边）：

```go
// continuationPrompt stands in for linePrompt while a command continues on the
// next row: the user ended the row with a backslash.
const continuationPrompt = "> "

// continuesLine reports whether a row continues on the next one, and returns it
// without the backslash that says so. Only an odd run of trailing backslashes
// continues: `\\` is one literal backslash, as in a shell.
func continuesLine(row string) (string, bool) {
	n := 0
	for i := len(row) - 1; i >= 0 && row[i] == '\\'; i-- {
		n++
	}
	if n%2 == 0 {
		return row, false
	}
	return row[:len(row)-1], true
}
```

2. `lineConsole` 字段（`history` 旁边）：`pending []string`（已回车、还等着下一行的物理行，**保留行尾 `\`**，重画要照原样画）、`lastCR bool`（`\r` 之后紧跟的 `\n` 不重复算回车）。

3. `Write` 的回车分支改为：

```go
case b == '\r' || b == '\n':
	s.mu.Lock()
	if b == '\n' && s.lastCR { // CRLF is one Enter
		s.lastCR = false
		s.mu.Unlock()
		continue
	}
	s.lastCR = b == '\r'
	row := string(s.line)
	s.line = nil
	if _, cont := continuesLine(row); cont {
		s.pending = append(s.pending, row)
		s.mu.Unlock()
		s.push("\r\n" + continuationPrompt)
		continue
	}
	line := s.composedLocked()
	s.pending = nil
	s.rememberLocked(line)
	s.mu.Unlock()
	s.push("\r\n")
	if s.onLine != nil {
		s.onLine(line)
	}
```

（其余分支里把 `s.lastCR = false` 复位——退格、Ctrl-C、普通字符都算"不是刚打了回车"。）

4. 两个小函数：

```go
// composedLocked is the line the console holds: the finished rows with the
// backslash that continued each removed, then the row being typed.
func (s *lineConsole) composedLocked() string {
	var b strings.Builder
	for _, row := range s.pending {
		trimmed, _ := continuesLine(row)
		b.WriteString(trimmed)
	}
	b.WriteString(string(s.line))
	return b.String()
}

// prompt prints the input prompt: `> ` while a command continues on the next
// row, `$ ` otherwise.
func (s *lineConsole) prompt() {
	s.mu.Lock()
	p := linePrompt
	if len(s.pending) > 0 {
		p = continuationPrompt
	}
	s.mu.Unlock()
	s.push("\r\n" + p)
}
```

5. Ctrl-C 分支加 `s.pending = nil`（任务 3 有测试钉它，这里先写上也行，行为一致）。

- [ ] **步骤 4：运行测试验证通过**

运行：`go test ./internal/app -run 'TestADBConsole|TestLineConsole|TestIdleConsole' -v`

预期：PASS（含原有的 `TestADBConsoleRecallsHistoryWithTheArrowKeys`、`TestADBConsoleDoesNotRepeatACommandInHistory`）。

- [ ] **步骤 5：`docs/CHANGELOG.md` 加条目**

在 `## 2026-12-01` 一节（没有就新建）追加：

```markdown
### 变更

- 「ADB 命令」控制台支持行尾 `\` 续行：粘贴一条用 `\` 拼接的多行命令时，它作为**一条**命令执行，不再逐行报 `adb.exe: unknown command …`。
- 「ADB 命令」粘贴 Windows 换行（`\r\n`）的多行文本时，每个换行只算一次回车，不再多跑一串空命令。
```

- [ ] **步骤 6：Commit**

```bash
gofmt -w internal/app/terminal.go internal/app/consolehistory_test.go
go vet ./... && go test ./internal/app
git add internal/app/terminal.go internal/app/consolehistory_test.go docs/CHANGELOG.md
git commit -m "feat: join backslash-continued rows in the adb command console

粘贴的多行命令（每行以 \\ 结尾）原来逐行执行，得到一串 unknown command。
续行在输入层合成一条逻辑命令：行尾奇数个反斜杠算续行，续行不入历史、不执行，
提示符换成 >；CRLF 只算一次回车。"
```

---

## 任务 2：`consoleCommand` —— 一行到 adb argv（纯函数）+ 接进 `runADBLine`

**文件：**
- 创建：`internal/app/consoleargs.go`
- 创建：`internal/app/consoleargs_test.go`
- 创建：`internal/core/adbcli.go`、`internal/core/adbcli_test.go`
- 修改：`internal/app/terminal.go`（`runADBLine`、`shellHint`、`consoleHint`、`newConsole` 的横幅）
- 测试：`internal/app/terminal_test.go`

- [ ] **步骤 1：编写失败的测试**

`internal/app/consoleargs_test.go`：

```go
package app

import (
	"slices"
	"strings"
	"testing"
)

func TestSplitConsoleArgsSplitsUnquotedWords(t *testing.T) {
	got, err := splitConsoleArgs("pull /sdcard/a.mp4 .")
	if err != nil {
		t.Fatalf("splitConsoleArgs() error: %v", err)
	}
	if want := []string{"pull", "/sdcard/a.mp4", "."}; !slices.Equal(got, want) {
		t.Fatalf("args = %q, want %q", got, want)
	}
}

func TestSplitConsoleArgsKeepsSpacesInsideQuotes(t *testing.T) {
	got, err := splitConsoleArgs(`pull "/sdcard/My Files/a.mp4" .`)
	if err != nil {
		t.Fatalf("splitConsoleArgs() error: %v", err)
	}
	if want := []string{"pull", "/sdcard/My Files/a.mp4", "."}; !slices.Equal(got, want) {
		t.Fatalf("args = %q, want %q", got, want)
	}
	// Both quote kinds, quoted text inside a word, and an empty argument.
	got, err = splitConsoleArgs(`install -r 'C:\Users\me\my app.apk' ""`)
	if err != nil {
		t.Fatalf("splitConsoleArgs() error: %v", err)
	}
	if want := []string{"install", "-r", `C:\Users\me\my app.apk`, ""}; !slices.Equal(got, want) {
		t.Fatalf("args = %q, want %q", got, want)
	}
}

func TestSplitConsoleArgsKeepsBackslashesInAPath(t *testing.T) {
	// A Windows path must survive: the console is not a shell, and a backslash
	// outside a row's end is a character.
	got, err := splitConsoleArgs(`push C:\tmp\a.apk /sdcard/`)
	if err != nil {
		t.Fatalf("splitConsoleArgs() error: %v", err)
	}
	if want := []string{"push", `C:\tmp\a.apk`, "/sdcard/"}; !slices.Equal(got, want) {
		t.Fatalf("args = %q, want %q", got, want)
	}
}

func TestSplitConsoleArgsReportsAnUnclosedQuote(t *testing.T) {
	for _, line := range []string{`pull '/sdcard/a.mp4 .`, `pull "/sdcard/a.mp4 .`} {
		if _, err := splitConsoleArgs(line); err == nil || !strings.Contains(err.Error(), "引号没有闭合") {
			t.Fatalf("splitConsoleArgs(%q) error = %v, want an unclosed-quote error", line, err)
		}
	}
}

func TestConsoleCommandSendsTheRestOfAShellLineVerbatim(t *testing.T) {
	// shell is the one subcommand the device parses again: its quotes, globs and
	// redirections must reach it as written.
	got, err := consoleCommand(`shell curl --header 'DNT: 1' https://example.com/a?b=1&c=2`)
	if err != nil {
		t.Fatalf("consoleCommand() error: %v", err)
	}
	want := []string{"shell", `curl --header 'DNT: 1' https://example.com/a?b=1&c=2`}
	if !slices.Equal(got, want) {
		t.Fatalf("args = %q, want %q", got, want)
	}
	if got, err := consoleCommand("shell"); err != nil || !slices.Equal(got, []string{"shell"}) {
		t.Fatalf("consoleCommand(shell) = %q, %v", got, err)
	}
}

func TestConsoleCommandSplitsArgsForTheOtherSubcommands(t *testing.T) {
	got, err := consoleCommand(`pull "/sdcard/My Files/a.mp4" .`)
	if err != nil {
		t.Fatalf("consoleCommand() error: %v", err)
	}
	if want := []string{"pull", "/sdcard/My Files/a.mp4", "."}; !slices.Equal(got, want) {
		t.Fatalf("args = %q, want %q", got, want)
	}
	// A word that merely starts with shell is not the subcommand.
	got, err = consoleCommand("shellbox ls")
	if err != nil {
		t.Fatalf("consoleCommand() error: %v", err)
	}
	if want := []string{"shellbox", "ls"}; !slices.Equal(got, want) {
		t.Fatalf("args = %q, want %q", got, want)
	}
}

func TestConsoleCommandIsEmptyForABlankLine(t *testing.T) {
	got, err := consoleCommand("   ")
	if err != nil || len(got) != 0 {
		t.Fatalf("consoleCommand(blank) = %q, %v", got, err)
	}
}
```

`internal/core/adbcli_test.go`：

```go
package core

import "testing"

func TestIsADBSubcommandKnowsTheCommonOnes(t *testing.T) {
	for _, word := range []string{"shell", "pull", "push", "install", "logcat", "devices", "connect", "disconnect", "reboot", "exec-out"} {
		if !IsADBSubcommand(word) {
			t.Fatalf("IsADBSubcommand(%q) = false, want true", word)
		}
	}
	for _, word := range []string{"", "curl", "ls", "pul", "cat"} {
		if IsADBSubcommand(word) {
			t.Fatalf("IsADBSubcommand(%q) = true, want false", word)
		}
	}
}
```

`internal/app/terminal_test.go` 追加（沿用该文件已有的 `newRunnerViewModel` / `readConsole`）：

```go
func TestADBConsolePassesAShellCommandToTheDeviceVerbatim(t *testing.T) {
	vm, calls := newRunnerViewModel(t, func(c core.Command) (core.Result, error) {
		for _, arg := range c.Args {
			if arg == "get-state" {
				return core.Result{Output: "device\n"}, nil
			}
		}
		return core.Result{Output: "ok\n"}, nil
	})
	profile := vm.Manager.Profiles()[0]
	if err := vm.Manager.Connect(context.Background(), profile.ID); err != nil {
		t.Fatalf("Connect() error: %v", err)
	}
	defer vm.Manager.Disconnect(context.Background(), profile.ID)

	console := newLineConsole("", nil)
	console.onLine = func(line string) {
		vm.runADBLine(profile, vm.Manager.Session(profile.ID), console, line)
	}
	defer console.Close()
	readConsole(t, console)
	if _, err := console.Write([]byte(`shell curl --header 'DNT: 1' https://example.com/a?b=1` + "\r")); err != nil {
		t.Fatalf("Write() error: %v", err)
	}
	readConsole(t, console)

	ran := calls()
	last := ran[len(ran)-1]
	if !strings.Contains(last, `shell curl --header 'DNT: 1' https://example.com/a?b=1`) {
		t.Fatalf("the last adb call was %q, want the shell command as written", last)
	}
}

func TestADBConsoleRefusesAnUnclosedQuote(t *testing.T) {
	var ran []string
	console := newLineConsole("", func(line string) { ran = append(ran, line) })
	drainLines(t, console)

	vm := newTestViewModel(t)
	profile := vm.Manager.Profiles()[0]
	vm.runADBLine(profile, vm.Manager.Session(profile.ID), console, `pull '/sdcard/a.mp4 .`)
	out := drainLines(t, console)
	if !strings.Contains(out, "引号没有闭合") {
		t.Fatalf("out = %q, want the quote told apart instead of running it", out)
	}
	if len(ran) != 0 {
		t.Fatalf("ran = %v, want nothing run", ran)
	}
}

func TestADBConsolePointsAtTheShellPrefixWhenTheCommandFails(t *testing.T) {
	vm, _ := newRunnerViewModel(t, func(c core.Command) (core.Result, error) {
		for _, arg := range c.Args {
			if arg == "get-state" {
				return core.Result{Output: "device\n"}, nil
			}
		}
		return core.Result{ExitCode: 1, Output: "adb.exe: unknown command curl"}, nil
	})
	profile := vm.Manager.Profiles()[0]
	if err := vm.Manager.Connect(context.Background(), profile.ID); err != nil {
		t.Fatalf("Connect() error: %v", err)
	}
	defer vm.Manager.Disconnect(context.Background(), profile.ID)

	console := newLineConsole("", nil)
	readConsole(t, console)
	vm.runADBLine(profile, vm.Manager.Session(profile.ID), console, "curl https://example.com")
	out := readConsole(t, console)
	if !strings.Contains(out, "unknown command") || !strings.Contains(out, "shell curl") {
		t.Fatalf("out = %q, want adb's error and the shell hint", out)
	}
	if queued := vm.drainToasts(); len(queued) != 1 {
		t.Fatalf("toasts = %+v, want one for the failed command", queued)
	}
}

func TestTheADBConsoleHintNamesTheContinuation(t *testing.T) {
	vm := newTestViewModel(t)
	vm.ConsoleTab = ConsoleADB
	session := core.Session{State: core.StateOnline, Serial: "emulator-5554"}
	if got := vm.consoleHint(session); !strings.Contains(got, `行尾的 \ 表示下一行接着写`) {
		t.Fatalf("hint = %q, want it to say a trailing backslash continues the line", got)
	}
}
```

- [ ] **步骤 2：运行测试验证失败**

运行：`go test ./internal/app -run 'TestSplitConsoleArgs|TestConsoleCommand|TestADBConsolePassesAShell|TestADBConsoleRefusesAnUnclosedQuote|TestADBConsolePointsAtTheShellPrefix|TestTheADBConsoleHintNamesTheContinuation' ./internal/core -run TestIsADBSubcommand`

预期：编译失败（`undefined: splitConsoleArgs`），即"功能缺失"。

- [ ] **步骤 3：实现 `consoleargs.go`**

```go
package app

import (
	"fmt"
	"strings"
)

// splitConsoleArgs cuts a console line into the argv adb gets. It is not a
// shell: only quotes group words, and a backslash is a character — a Windows
// path typed into `push` must survive. An unclosed quote is reported instead of
// guessed at.
func splitConsoleArgs(line string) ([]string, error)

// consoleCommand is one console line as adb's argv. `shell` is the one
// subcommand the device parses a second time, so everything after it goes as a
// single argument, quotes and all; every other subcommand gets argv.
func consoleCommand(line string) ([]string, error)
```

实现要点（签名与测试决定不了的部分）：

- `splitConsoleArgs` 一遍扫描：`'` / `"` 进入对应引号模式直到同一个字符；引号内一律字面；引号外遇到空格/制表符结束一个词；一个词成立的条件是"读到过字符或引号"（空引号产生空参数，连续空格不产生空参数）；扫完仍在引号里 → `fmt.Errorf("引号没有闭合：%c", quote)`。
- `consoleCommand`：`strings.TrimSpace`；空 → `nil, nil`；用 `trimmed == "shell"` 或 `strings.HasPrefix(trimmed, "shell ")` / `"shell\t"` 判断（`shellbox` 不算），命中则返回 `[]string{"shell", strings.TrimLeft(rest, " \t")}`（rest 为空时只返回 `[]string{"shell"}`）；否则 `splitConsoleArgs(trimmed)`。

- [ ] **步骤 4：实现 `core/adbcli.go`**

```go
// adbSubcommands are the adb subcommands the console knows by name. Anything
// else is still run — the console reports a hint instead of guessing — but the
// table keeps a typo from being read as a command for the device.
var adbSubcommands = map[string]struct{}{ /* shell pull push install … */ }

// IsADBSubcommand reports whether word is an adb subcommand.
func IsADBSubcommand(word string) bool
```

表里放：`attach backup bugreport connect devices disconnect emu exec-out features forward get-devpath get-serialno get-state help install install-multiple jdwp keygen kill-server list logcat mdns pair pull push reconnect reboot remount restore reverse root sideload start-server sync tcpip track-jdwp uninstall unroot usb version wait-for-device`（外加 `host-features`）。

- [ ] **步骤 5：接进 `runADBLine` 与文案**

`internal/app/terminal.go`：

```go
// shellHint is printed after a command adb did not recognise: the user almost
// always meant to run it on the device.
const shellHint = "提示：设备上的命令要写在 shell 后面，例如 shell curl https://example.com"
```

`runADBLine` 改成：

```go
func (vm *ViewModel) runADBLine(profile core.Profile, session core.Session, lines *lineConsole, line string) {
	if cmd := strings.TrimSpace(line); cmd == "clear" || cmd == "cls" {
		lines.clearScreen()
		return
	}
	args, err := consoleCommand(line)
	if err != nil {
		lines.push("\r\n" + err.Error() + "\r\n")
		lines.prompt()
		return
	}
	if len(args) == 0 {
		lines.prompt()
		return
	}
	if session.State != core.StateOnline || session.Serial == "" {
		lines.push("\r\n" + IdleConsoleText + "\r\n")
		vm.FailText(IdleConsoleText)
		return
	}
	output, err := vm.Manager.RunADB(context.Background(), profile.ID, args, 2*time.Minute)
	if err != nil {
		lines.push("\r\n" + err.Error() + "\r\n")
		if !core.IsADBSubcommand(args[0]) {
			lines.push(shellHint + "\r\n")
		}
		lines.prompt()
		vm.Fail(err)
		return
	}
	// …输出与 prompt 与今天一致
}
```

（中间的 `strings.Fields` 整段删除。）

`consoleHint` 的 ADB 分支换成 §1.8 的文案；`newConsole` 里 `newLineConsole` 的横幅换成 §1.8 的文案。

- [ ] **步骤 6：运行测试验证通过**

运行：`go test ./internal/app ./internal/core -run 'TestADBConsole|TestConsoleCommand|TestSplitConsoleArgs|TestSplitConsole|TestIsADBSubcommand|TestTheADBConsoleHint|TestConsoleHint|TestLineConsole|TestIdleConsole' -v`

预期：PASS。特别确认这两条旧的仍然绿：`TestADBConsoleRunsCommands`（`pull /sdcard/a.mp4 .`）、`TestADBConsoleErrorPathCompletes`（`cat /proc/meminfo` 仍打印 `unknown command` 并且只有一个错误提示条——`cat` 不在子命令表里，会多打一行提示，但提示条仍是一条）。

- [ ] **步骤 7：`docs/CHANGELOG.md` 追加**

```markdown
- 「ADB 命令」里 `shell` 之后的命令原样交给设备：引号里的空格、通配符与重定向都由设备端 shell 解释，`shell curl --header 'DNT: 1' …` 这种写法能跑通。
- 「ADB 命令」其余子命令支持带引号的参数：`pull "/sdcard/My Files/a.mp4" .`；Windows 路径里的反斜杠原样保留。
- 「ADB 命令」引号没闭合时行内提示「引号没有闭合」并且不执行，不再把半条命令发给设备。
- 命令失败且首词不是 adb 子命令时，「ADB 命令」补一句提示：设备上的命令要写在 `shell` 后面。
```

- [ ] **步骤 8：Commit**

```bash
gofmt -w internal/app/consoleargs.go internal/app/consoleargs_test.go internal/core/adbcli.go internal/core/adbcli_test.go internal/app/terminal.go internal/app/terminal_test.go
go vet ./... && go test ./...
git add internal/app/consoleargs.go internal/app/consoleargs_test.go internal/core/adbcli.go internal/core/adbcli_test.go internal/app/terminal.go internal/app/terminal_test.go docs/CHANGELOG.md
git commit -m "feat: give the adb command console adb's argv

strings.Fields 把 --header 'DNT: 1' 拆成三个参数，引号在设备端全丢了。
shell 之后整段原文一个参数（core 里既有写法就是这个形状），其余子命令按
引号切词、反斜杠字面保留；引号没闭合行内报错，不再发半条命令。"
```

---

## 任务 3：续行块的重画、↑/↓ 与 Ctrl-C

**文件：**
- 修改：`internal/app/terminal.go`（`lineRowsWith`、`repaint`、`recall`、Ctrl-C 分支）
- 测试：`internal/app/consolehistory_test.go`、`internal/app/consoleclear_test.go`

- [ ] **步骤 1：编写失败的测试**

`internal/app/consolehistory_test.go` 追加：

```go
func TestADBConsoleRecallsAContinuedCommandAsOneLine(t *testing.T) {
	console := newLineConsole("", nil)
	console.cols = func() int { return 80 }
	drainLines(t, console)

	typed(console, `shell curl https://example.com \`+"\r")
	typed(console, `--header 'DNT: 1'`+"\r")
	drainLines(t, console)
	typed(console, "\x1b[A")

	want := `shell curl https://example.com --header 'DNT: 1'`
	if got := console.Line(); got != want {
		t.Fatalf("Up = %q, want the joined command", got)
	}
}

func TestADBConsoleErasesTheContinuedRowsWhenRecalling(t *testing.T) {
	console := newLineConsole("", nil)
	console.cols = func() int { return 80 }
	drainLines(t, console)
	typed(console, "shell ls\r")                           // the history entry
	typed(console, `shell curl https://example.com \`+"\r") // row 1 of the block
	typed(console, `--header 'DNT: 1' \`+"\r")             // row 2 of the block
	drainLines(t, console)

	typed(console, "\x1b[A")
	out := drainLines(t, console)
	// Two block rows plus the row the prompt sits on: all three are cleared,
	// then the entry is drawn on one.
	if got := strings.Count(out, "\x1b[K"); got != 3 {
		t.Fatalf("cleared %d rows, want 3 (two continued rows and the prompt): %q", got, out)
	}
	if !strings.Contains(out, "\r$ shell ls") {
		t.Fatalf("out = %q, want the history entry redrawn", out)
	}
	if strings.Contains(out, "$ shell curl") {
		t.Fatalf("out = %q, want the continued block gone", out)
	}
}

func TestADBConsoleKeepsTheContinuedTextAsTheDraft(t *testing.T) {
	console := newLineConsole("", nil)
	drainLines(t, console)
	typed(console, "shell ls\r")
	typed(console, `shell curl \`+"\r")
	typed(console, "half")
	drainLines(t, console)

	typed(console, "\x1b[A")
	if got := console.Line(); got != "shell ls" {
		t.Fatalf("Up = %q, want the previous command", got)
	}
	typed(console, "\x1b[B")
	if got := console.Line(); got != "shell curl half" {
		t.Fatalf("Down = %q, want the continued text back, as one line", got)
	}
}

func TestADBConsoleCancelDropsTheContinuedRows(t *testing.T) {
	var ran []string
	console := newLineConsole("", func(line string) { ran = append(ran, line) })
	drainLines(t, console)

	typed(console, `shell curl \`+"\r")
	typed(console, "\x03") // Ctrl-C
	if out := drainLines(t, console); !strings.Contains(out, "^C") {
		t.Fatalf("out = %q, want the cancel echoed", out)
	}
	typed(console, "shell ls\r")
	if len(ran) != 1 || ran[0] != "shell ls" {
		t.Fatalf("ran = %v, want the abandoned rows not joined into the next command", ran)
	}
}
```

`internal/app/consoleclear_test.go` 追加（沿用该文件的 `\x1b[K` 计数手法）：

```go
func TestADBConsoleRepaintsAWrappedContinuedRow(t *testing.T) {
	console := newLineConsole("", nil)
	console.cols = func() int { return 20 }
	drainLines(t, console)

	// A continued row that wrapped takes several rows of the screen. Recalling
	// over it must clear all of them, exactly as a wrapped command does.
	row := `shell curl https://example.com/a-very-long-path \`
	typed(console, row+"\r")
	written := lineRowsWith(linePrompt, row, 20)
	if written < 3 {
		t.Fatalf("the row takes %d rows, too few to wrap", written)
	}
	drainLines(t, console)

	typed(console, "\x03") // drop the block, keeping the wrapped row on screen
	drainLines(t, console)
	typed(console, "shell ls\r")
	drainLines(t, console)
	typed(console, "\x1b[A")
	typed(console, "\x1b[B")
	out := drainLines(t, console)
	if got := strings.Count(out, "\x1b[K"); got != written {
		t.Fatalf("cleared %d rows, want %d: %q", got, written, out)
	}
}
```

- [ ] **步骤 2：运行测试验证失败**

运行：`go test ./internal/app -run 'TestADBConsoleRecallsAContinuedCommand|TestADBConsoleErasesTheContinuedRows|TestADBConsoleKeepsTheContinuedText|TestADBConsoleCancelDrops|TestADBConsoleRepaintsAWrappedContinuedRow' -v`

预期：
- `Recalls…` 可能已经 PASS（历史里已是一条逻辑行，任务 1 就成立了）——**留着**，它钉住的是 D2。
- `ErasesTheContinuedRows…` FAIL：只清了 1 行（`\x1b[K` 计数 1），且 `$ shell curl` 还在。
- `KeepsTheContinuedText…` FAIL：`Down` 得到 `half`，丢了续行；或 `Up` 后残句没被收进草稿。
- `CancelDrops…` 可能 PASS（任务 1 已加 `pending = nil`）——留着钉行为。
- `RepaintsAWrappedContinuedRow` FAIL：清的行数不够。

- [ ] **步骤 3：实现**

1. `lineRows` 旁边加：

```go
// lineRowsWith is lineRows for any prompt: a continued row starts with `> `
// instead of `$ `.
func lineRowsWith(prompt, text string, width int) int {
	return (displayCells(prompt) + displayCells(text) + width - 1) / width
}

// promptAt is the prompt drawn before row i of a continued block.
func promptAt(i int) string
```

（`lineRows(text, width)` 改成 `lineRowsWith(linePrompt, text, width)` 的薄包装，`TestLineRowsCountsCellsNotCharacters` 不动。）

2. `recall` 把旧状态整块交给重画：

```go
	fromBlock := append([]string(nil), s.pending...)
	fromText := string(s.line)
	...
	s.pending = nil
	s.line = []byte(text)
	...
	s.repaint(fromBlock, fromText, text)
```

草稿也改成逻辑行：`if s.cursor == len(s.history) { s.draft = s.composedLocked() }`，还原时 `s.pending = nil; s.line = []byte(s.draft)`。

3. `repaint` 换成按「块 + 当前行」算总行数、擦完再逐行重画：

```go
// repaint replaces whatever the console draws for a command — the finished rows
// of a continued command plus the row being typed — with one row holding text.
// The console owns those rows, so recalling over a command that continued must
// erase every one of them, or the tail stays on screen.
func (s *lineConsole) repaint(block []string, fromText, text string)
```

算法（其余是现有 `repaint` 的搬运）：
- `width` 取值与今天一致（`cols()`，默认 80）；
- 旧状态行数 = `Σ lineRowsWith(promptAt(i), block[i], width)` + `lineRowsWith(lastPrompt, fromText, width)`，其中 `lastPrompt` 在 `block` 非空时是 `continuationPrompt`；
- 新状态行数 = `lineRowsWith(linePrompt, text, width)`；
- 擦除 `max(旧, 新)` 行：光标先按旧状态最后一行上移 `lastRows-1`，再上移块所占的 `Σ`，逐行 `\x1b[K`（行间 `\r\n`），然后 `\r` + 上移 `rows-1`；
- 重画：`block` 不为空时逐行 `promptAt(i)+block[i]`，靠 `promptAt(i)` 与行间的 `\r\n` 换下去，最后一行之后直接打 `linePrompt+text`。

4. Ctrl-C 分支已有 `s.pending = nil`（任务 1）——确认它在清 `s.line` 的同一处。

- [ ] **步骤 4：运行测试验证通过**

运行：`go test ./internal/app -run 'TestADBConsole' -v`

预期：PASS，且原有 `TestADBConsoleRepaintsTheWholeWrappedLine`、`TestADBConsoleRepaintsAWrappedChineseLine`、`TestADBConsoleRepaintsTheRecalledLine` 仍绿（没有续行时总行数退化成今天的行为）。

- [ ] **步骤 5：`docs/CHANGELOG.md` 追加**

```markdown
- 「ADB 命令」翻历史时，续行的多行命令作为一条记录被整体换成一行：原来只换掉最后一行，上面的续行留在屏上；↑ 也会把没写完的续行收进草稿，↓ 回来是拼好的一行。
```

- [ ] **步骤 6：Commit**

```bash
gofmt -w internal/app/terminal.go internal/app/consolehistory_test.go internal/app/consoleclear_test.go
go vet ./... && go test ./...
git add internal/app/terminal.go internal/app/consolehistory_test.go internal/app/consoleclear_test.go docs/CHANGELOG.md
git commit -m "feat: repaint and recall a continued command as one block

续行块在屏幕上占多行，而 repaint 只按当前行算行数：翻历史时上面的续行留在
屏上。改成按「块 + 当前行」算总行数，擦完再逐行重画；草稿也换成拼好的逻辑行。"
```

---

## 任务 4：文档

**文件：**
- 修改：`docs/ui-and-console.md`（§5.2、§5.6、§10、§12）
- 修改：`docs/architecture.md`（§15 决策记录）
- 修改：`docs/CHANGELOG.md`（已知限制一条）

- [ ] **步骤 1：`docs/ui-and-console.md` §5.2** 把 ADB 命令模式的提示行换成 §1.8 的文案（与代码逐字一致）。

- [ ] **步骤 2：`docs/ui-and-console.md` §5.6** 在「历史（↑/↓）」之前插入两段，并把历史段改成"一条逻辑命令一条记录"；顺手改掉旧段落里对 `repaint(from, text)` 的签名描述（现在是 `repaint(block, fromText, text)`）与文末那一串测试名（补上 `TestADBConsoleJoinsABackslashContinuedCommand`、`TestADBConsoleRunsAPastedMultiLineCommandOnce`、`TestADBConsoleErasesTheContinuedRowsWhenRecalling`、`TestConsoleCommandSendsTheRestOfAShellLineVerbatim`）：

```markdown
**续行（`\`）**：行尾的 `\` 表示下一行接着写，续行时不执行、不进历史，提示符换成 `> `。判据是行尾**奇数个**反斜杠（`\\` 是一个字面反斜杠）。拼法就是 shell 的：`\` 与它后面的换行一起删掉——粘贴的 `… events' \` 后面本来就有一个空格，所以拼出来仍是一个空格。历史里存的是拼好的**一条**逻辑行，↑/↓ 翻的是这一条；翻回来时整块续行一起擦掉、重画成一行（`repaint` 按「块 + 当前行」算行数）。

**粘贴**：整块文本里的每个换行只算一次回车（`\r\n` 不再变成两次，屏幕上不再多跑一串空命令）。以 `\` 结尾的行拼进上一条，其它行照旧一行一条。

**`shell` 之后原样交给设备**：`shell` 是唯一设备端还会再解析一遍的子命令，因此它后面整段原文作为**一个**参数交给 adb（`adb -s X shell "curl --header 'DNT: 1' …"`）：引号里的空格、通配符、重定向都归设备端 shell。其余子命令（`pull` / `push` / `install` …）按引号切词（`consoleargs.go`），反斜杠是普通字符——Windows 路径原样保留；引号没闭合行内报错、不执行。首词不是 adb 子命令时仍然执行（白名单在 `core.IsADBSubcommand`，不猜），失败后补一行「设备上的命令要写在 shell 后面」。
```

- [ ] **步骤 3：`docs/ui-and-console.md` §10 陷阱清单** 加三行：

| 陷阱 | 表现 | 正确做法 |
|---|---|---|
| 把回车当成"一行就是一条命令" | 粘贴 `\` 拼接的多行命令，逐行报 `unknown command` | 行尾奇数个 `\` = 续行，合成一条（§5.6） |
| `\r\n` 当两次回车 | 每条命令后多跑一条空命令，屏幕一串空 `$` | `\r` 后面紧跟的 `\n` 丢掉 |
| 重画只算当前行、忘了上面的续行块 | 翻历史时续行留在屏上 | `repaint` 按「块 + 当前行」算行数 |
| 用 `strings.Fields` 切控制台输入 | 引号里的空格被拆开，`shell` 之后设备端拿到的是没有引号的命令 | `shell` 之后整段一个参数；其余用 `splitConsoleArgs` |

- [ ] **步骤 4：`docs/ui-and-console.md` §12 文件索引** 加：

| 控制台一行的解析（`splitConsoleArgs` / `consoleCommand`） | `internal/app/consoleargs.go` |
| adb 子命令白名单（`IsADBSubcommand`） | `internal/core/adbcli.go` |

- [ ] **步骤 5：`docs/architecture.md` §15 决策记录** 加一行：

| 主题 | 决定 | 代价 |
|---|---|---|
| 「ADB 命令」的 `shell` 参数 | 第一个词是 `shell` 时，它后面整段原文作为**一个**参数交给 adb，逐词加引号的方案不用 | 引号、通配、重定向的解释权归设备端 shell，与本应用无关；代价是我们不再对 `shell` 后面的内容做任何词法处理（`"a\"b"` 这类写法只能改用单引号），换来的是一条不用维护的转义规则。非 `shell` 子命令才切词，且反斜杠不转义（Windows 路径） |

- [ ] **步骤 6：`docs/CHANGELOG.md` 追加已知限制**

```markdown
### 已知限制

- 「ADB 命令」不支持只靠引号跨行：`'…` 换行 `…'` 会被当成引号没闭合。行尾加 `\` 即可，续行时 `\` 与换行会被删掉。
```

- [ ] **步骤 7：Commit**

```bash
gofmt -l .   # 必须无输出
go vet ./... && go test ./...
git add docs/ui-and-console.md docs/architecture.md docs/CHANGELOG.md
git commit -m "docs: write down how the adb console joins and parses a line

§5.6 之前只讲历史、重画与 clear；续行、粘贴、shell 的参数原样传递都是这次
新增的行为，陷阱清单补四条，决策记录写清为什么不逐词加引号。"
```

---

## 附录 A：逐字文案汇总

| 位置 | 文案 |
|---|---|
| 续行提示符 | `> ` |
| `consoleHint`（已连接，ADB 命令） | `已连接 <serial> · 输入 adb 子命令，如 pull /sdcard/a.mp4 .（不用写 adb 与 -s）· 行尾的 \ 表示下一行接着写 · ↑/↓ 翻历史命令 · clear 清屏` |
| 控制台横幅（ADB 命令） | `adb 命令 · 例如 shell ls /sdcard、pull /sdcard/a.mp4 . · 设备上的命令以 shell 开头` |
| 引号没闭合 | `引号没有闭合：' `（或 `"`） |
| 子命令提示 | `提示：设备上的命令要写在 shell 后面，例如 shell curl https://example.com` |

## 附录 B：验收命令

```sh
gofmt -l .                                  # 无输出
go vet ./...
go test ./internal/app ./internal/core      # 全绿
go test ./...                               # 全绿
go build ./cmd/tailcat-manager
```

真机手验（需要一台连上的设备，`docs/verification.md` 记一笔）：把截图里那条 `curl` 命令补上 `shell ` 前缀、整块粘进「ADB 命令」，应看到**一条**命令及其输出；再按 ↑ 应翻回拼好的一行。
