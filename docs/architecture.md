# Tailcat Manager（Go 版）技术文档

> 本文档描述当前 `feat/go-rewrite` 分支的实现。行为基线是 `tailcat-tool-swift/`（Swift v0.1.9，commit `29ff494`），那份代码作为独立 git 仓库保留在本目录下、对主仓库 git-ignore。
>
> 规模：生产代码 53 个文件 / 6657 行，测试 22 个文件 / 3823 行，127 个用例。

## 目录

1. [背景与目标](#1-背景与目标)
2. [总体架构](#2-总体架构)
3. [目录结构](#3-目录结构)
4. [核心接口](#4-核心接口)
5. [数据与持久化](#5-数据与持久化)
6. [会话状态机](#6-会话状态机)
7. [两种连接方式](#7-两种连接方式)
8. [外部干预检测](#8-外部干预检测)
9. [设备操作与任务](#9-设备操作与任务)
10. [平台适配](#10-平台适配)
11. [界面层](#11-界面层)
12. [安全设计](#12-安全设计)
13. [测试策略](#13-测试策略)
14. [构建、体积与依赖](#14-构建体积与依赖)
15. [设计决策记录](#15-设计决策记录)
16. [已知缺口与后续工作](#16-已知缺口与后续工作)
17. [关键文件索引](#17-关键文件索引)

---

## 1. 背景与目标

原项目是 SwiftUI 应用，只覆盖 macOS 13+ / arm64，并且把 `tailcat` 当外部命令行使用：每台设备起一条 `tailcat forward` 子进程，从 stderr 里正则匹配 `# forwarding 127.0.0.1:PORT -> remote localhost:5555` 来判断就绪，靠 `socat` 桥配合一个独立的 `tailcat-adb` CLI 工具工作。

Go 版的两条主线：

1. **跨平台统一**：macOS（arm64/amd64）、Windows（amd64）、Linux（amd64）一套代码、一套功能，纯 Go、无 cgo，任意机器可交叉编译。
2. **把传输层变成库**：`github.com/tailscale/tailcat` 本身就是库（CLI 只是它的一层壳）。内嵌之后，外部二进制、stderr 解析、端口就绪竞态、内联 DERP 回环服务、socat 桥、CLI 会话识别这一整条链路全部消失。

用户只需安装 **`adb`（必需）** 和 **`scrcpy`（可选）**。

### 非目标

- tailcat **server** 侧（监听端）功能；本应用只做客户端/转发端。
- 外部部署、内嵌视频/终端、云同步、应用内自动更新。
- 识别或接管 `tailcat-adb` CLI 自己创建的 socat 桥（该功能已随 CLI 模式一起移除）。
- 从 Swift 版迁移数据（用户明确不需要）。

---

## 2. 总体架构

三层，依赖方向严格单向：

```
cmd/tailcat-manager   →   internal/app   →   internal/core   →   internal/platform
                                              ↘ tailcat（仅 4 个文件）
                                              ↘ internal/credstore（凭据库适配）
```

- **`internal/core`**：平台无关业务。会话状态机、转发、探测、身份、DERP 归一化、配置、脱敏、任务、干预检测、历史接口。**不 import mygo、onevra，也不 import app**，因此全部可无图形环境单测。
- **`internal/platform`**：每个 OS 唯一实现。工具发现、默认目录、进程树终止、文件锁、包管理器、终端、唤醒。**不 import core**（core 定义接口，platform 提供能力），避免循环依赖。
- **`internal/app`**：mygo + onevra 视图层。只读 core 快照、只调 core 方法。
- **`internal/credstore` / `internal/history`**：两个"适配器"包，分别封装系统凭据库与 SQLite，core 只认接口。

### 并发模型

Swift 用 `@MainActor` + `ObservableObject`。Go 版：

```go
// core：所有公开方法可并发调用，状态由一把互斥锁保护
type Manager struct {
    mu      sync.Mutex
    changed chan struct{} // 容量 1，自动合并通知
    ...
}
func (m *Manager) notify() { select { case m.changed <- struct{}{}: default: } }

// app：单一消费循环，把通知变成一次重绘
go func() {
    for range manager.Changed() {
        mygo.RunOnMain(func() { window.Invalidate() })
    }
}()
```

`ui.Context.Invalidate()` / `Window.Invalidate` 官方保证可从任意 goroutine 调用，因此不需要观察者框架。

**generation token**：每次连接/断开都生成新的 `uuid`，写进 `m.generations[id]`；所有异步回调（监视循环、任务收尾、日志回调、探测结果）落状态前都先 `isCurrentLocked(id, gen)`，否则丢弃。这取代了 Swift 的 `Task.cancel` + generation 双保险。

---

## 3. 目录结构

```
cmd/tailcat-manager/
  main.go              启动、单实例、配置装配、--demo
  resources/tray.png   托盘模板图标（32×32）
internal/app/          视图层
  app.go        App 生命周期、安装、终端、托盘刷新
  state.go      ViewModel：侧栏、状态点、工具健康、编辑器请求
  shell.go      窗口（onevra sidebar shell）+ 重绘桥
  sidebar.go    （并入 state.go）
  detail.go     工具栏、概览 9 行、日志页
  actions.go    复制、提升临时设备、Shell、APK、上传、下载、终端
  editor.go     设备表单 + 校验 + 连接方式开关
  transfer.go   上传/下载表单 + 远端路径校验
  settings.go   工具设置
  reachability.go 批量连通测试表
  attention.go  外部干预对话框
  tasks.go      任务面板
  tray.go       托盘菜单（随状态重建）
  demo.go       --demo 假环境（假 Runner / 假 Forwarder）
  strings/文案   集中在各视图 + core/messages.go
internal/core/
  model.go      8 态连接状态、4 态任务状态、中文标签
  session.go    Session / SessionLog / Profile / RelayPreset
  task.go       Task
  err.go        Error（面向用户的错误）、ErrCancelled、ErrUnsupported
  messages.go   文案常量（脱敏占位、超长行截断）
  redact.go     Plausible / Redact / Redactor
  config.go     Configuration + ConfigStore（原子写、权限、反符号链接）
  credential.go CredentialStore + 内存实现 + 缓存装饰器 + 长度上限
  tools.go      ToolComponent / ToolSettings / 工具路径解析
  command.go    Command / Result / Runner 接口
  runner.go     ExecRunner（双管道、UTF-8 边界、尾部 1 MiB、超时/取消）
  relay.go      DERP 归一化 → *tailcfg.DERPMap
  identity.go   设备身份（与 tailcat `--key=` 同格式）
  forwarder.go  转发器（tailcat.Client + net.Listener + ProxyConns）
  pinger.go     链路探测（DiscoPing）
  reachability.go 批量探测（3 并发）
  installer.go  adb/scrcpy 安装（brew/winget/apt/dnf/pacman）
  history.go    Recorder 接口 + Task/Log/Reachability 记录
  attention.go  外部干预规则 + needsAction
  manager.go    状态机总控（连接/断开/监视/重试/Shutdown）
  manager_devices.go 设备与预设的增删改（含直连设备）
  manager_tasks.go   设备操作、任务、诊断、设备信息
internal/platform/
  paths_{unix,windows}.go      配置目录、默认路径
  toolfind_{unix,windows}.go   adb/scrcpy/brew/winget 查找
  kill_{unix,windows}.go       进程组/进程树终止、存活检测
  lock_{unix,windows}.go       身份文件独占锁
  pkg_{darwin,linux,windows}.go 包管理器探测
  terminal_{darwin,linux,windows}.go 终端
internal/credstore/store.go    mygo.Secrets → CredentialStore
internal/history/sqlite.go     modernc.org/sqlite → Recorder
internal/compat/compat_test.go 第三方 API 契约（编译期断言）
```

---

## 4. 核心接口

全部定义在 `internal/core`，实现分散在各层，测试注入假实现。

```go
// 外部进程（只剩 adb / scrcpy）
type Runner interface {
    Start(ctx context.Context, c Command, onOutput func(string)) (*Proc, error)
    Run(ctx context.Context, c Command, onOutput func(string)) (Result, error)
}

// 设备通道（生产实现是 Forwarder，测试注入假实现）
type ChannelOpener interface {
    Open(ctx context.Context, req ForwardRequest, onLog func(string)) (*ForwardConn, error)
}

// 链路探测（Pinger 实现；Reachability 的 Prober 与之一致）
type Prober interface {
    Ping(ctx context.Context, deviceID uuid.UUID, address string, seconds int, relay RelayConfig) (PingOutcome, error)
}

// 凭据
type CredentialStore interface {
    Read(id uuid.UUID) (string, bool, error)
    Write(address string, id uuid.UUID) error
    Delete(id uuid.UUID) error
}

// 身份（IdentityStore 实现）
type IdentityProvider interface {
    Identity(ctx context.Context, name string) (Identity, error)
    NodeKey(ctx context.Context, name string) (key.NodePrivate, error)
}

// 历史（nil 表示只留内存）
type Recorder interface {
    RecordTask(TaskRecord) error
    RecordLog(LogRecord) error
    RecordReachability([]ReachabilityRecord) error
    RecentTasks(limit int) ([]Task, error)
    Close() error
}
```

`tailcat` 的 import 只允许出现在 `forwarder.go`、`pinger.go`、`identity.go`、`relay.go` 四个文件里，其余代码面对窄接口，方便替换或打补丁。

### tailcat 库用法对照

| 原 CLI 调用 | Go 库等价物 |
|---|---|
| `tailcat parse <addr>` | `tailcat.ParseAddr(addr)` |
| `genkey --client --key=<file>` | `tailcat.NewPrivateKey()` + `json.MarshalIndent(priv,"","\t")`（0600，格式逐字节一致） |
| `--key=<file> printpub` | `json.Unmarshal` → `priv.Private.Public().String()`（`nodekey:<64 hex>`） |
| `forward --bind=127.0.0.1 <addr> <local>:<remote>` | `net.Listen` + `&tailcat.Client{Server,Key,Logf}` + `DialTCPPort` + `tailcat.ProxyConns` |
| `ping --timeout=5s <addr>` | `cl.DiscoPing(ctx)` → `ipnstate.PingResult{LatencySeconds, Endpoint, DERPRegionCode}` |
| `--derpmap-url=<url>` / 内联 JSON 回环服务 | `addr.Resolve(ctx, *tailcfg.DERPMap)`，直接吃内存 map |

---

## 5. 数据与持久化

四块数据，四套语义，**永不混在一个文件里**：

| 数据 | 位置 | 权限 | 说明 |
|---|---|---|---|
| 设备配置、DERP 预设 | `<配置目录>/configuration.json` | 0700 / 0600 | 原子写（临时文件 + rename），pretty 2 空格，`profiles → tools → relayPresets` 字段顺序稳定；拒绝符号链接 |
| `tc...` 连接地址 | 系统凭据库 | 由系统管理 | macOS Keychain / Windows Credential Manager / Linux Secret Service；上限 2560 字节（Windows 的最小上限，全平台统一） |
| 设备身份私钥 | `<配置目录>/Identities/<名字>.private.json` | 0700 / 0600 | 名字形如 `<uuid>-connection` / `<uuid>-probe`；格式与 `tailcat --key=` 完全一致 |
| 历史（任务/日志/连通测试） | `<配置目录>/history.db` | 0600 | SQLite，纯 Go 驱动；删掉即清空历史，不影响使用。**写入绝不在管理器锁内进行**：通道日志先进内存队列（容量 256，满则丢弃），由独立协程写库；历史库自己的提交队列满时也直接跳过。界面每帧都要读管理器锁，任何写库都可能在磁盘繁忙时冻结窗口 |

`直连（本地 ADB）` 设备的目标地址（IP:端口 或 USB 序列号）存在配置里——**它不是凭据**；凭据库只放 `tc...`。

配置目录：

| 平台 | 路径 |
|---|---|
| macOS | `~/Library/Application Support/TailcatManager` |
| Linux | `${XDG_CONFIG_HOME:-~/.config}/TailcatManager` |
| Windows | `%AppData%\TailcatManager` |

未知字段会被忽略而不是拒绝（`TestConfigIgnoresUnknownKeys`），所以以后加/删字段不会让旧文件读不动。

`history.db` 三张表：

```sql
tasks(id, device_id, device_name, serial, title, started_at, ended_at, state, output)
channel_logs(device_id, at, text)
reachability(device_id, name, state, latency, route, detail, checked_at)
```

---

## 6. 会话状态机

9 个状态（Swift 是 7 个，新增 `needsAction` 与 `tunnelLost`）：

| 值 | 中文标签 | Busy |
|---|---|---|
| `disconnected` | 未连接 | |
| `connecting` | 正在连接 | ✓ |
| `online` | ADB 已连接 | |
| `offline` | ADB 离线 | |
| `unauthorized` | ADB 待授权 | |
| `disconnecting` | 正在断开 | ✓ |
| `failed` | 连接失败 | |
| `needsAction` | 等待处理 | |
| `tunnelLost` | Tailcat 断开 | |

```
                  connect()
disconnected ────────────────► connecting ──listener ok + adb device──► online
     ▲                              │                                   │
     │                              ├─ adb unauthorized ──► unauthorized│
     │                              ├─ 连接异常 ──────────► failed      │
     │                              ▼                                   ▼
     └──── disconnecting ◄──── disconnect() 任意态          get-state≠device ──► offline
                                                                             │ 6 次退避重试
                                                                             ▼
                                                                          failed
online/offline ──外部干预──► needsAction ──用户选择重连/改端口──► connecting
                                 └──── 稍后 ────► needsAction（保持）
online ──隧道与端到端都不答──► tunnelLost ──重建通道成功/通道自愈──► online
```

不变式：

1. 连接、断开、诊断、任务都绑定 generation；过期回调一律丢弃。
2. 断开顺序：**关监听器 → 关活跃连接 → `Client.Close()` → `adb disconnect`**。先把本地入口关掉，才不会有新连接在 `adb disconnect` 之后又接进来。
3. **只有 `offline` 和 `tunnelLost` 会重试**，`unauthorized` 和 `needsAction` 都不重试——后者尤其重要，否则用户刚 `adb disconnect` 又会被偷偷连回去。两者的恢复动作不同：`offline` 只 `adb connect`，`tunnelLost` 重建整条通道（见 §7.1）。
4. 重试退避 2/4/8/16/30/30 秒，第 6 次后提示"请检查设备后重新连接"。
5. `Connect`/`Disconnect` 是**同步**方法，界面在 goroutine 里调；渲染线程绝不直接调。
6. **判活不只看 `get-state`**：它回答的是 adb server 的缓存，tailcat 通道静默死亡时仍然回 `device`。真正的判活与分层归因见 §7.1。

---

## 7. 两种连接方式

### 7.1 通过 Tailcat 转发（默认）

```
表单：tc... 地址 + 本地端口(可空) + 远端 ADB 端口 + DERP(默认/预设/自定义)
```

流程：校验地址 → 取/建 `connection` 身份 → 绑定本地端口（固定端口或 5556–5655）→ 建 `tailcat.Client` → `adb connect 127.0.0.1:<port>` → 轮询 `get-state` → 启动监视。

端口绑定成功即就绪，**没有 5 秒等待，也不解析 stderr**。

监视由两个循环组成（都绑定同一个 generation，`Disconnect` 一次取消）：

| 循环 | 间隔 | 做什么 | 写状态 |
|---|---|---|---|
| 隧道探活 | 2 秒 | `tailcat.Client.DiscoPing`（4 秒上限），连续 2 次无响应算「隧道静默」 | 否，只记计数 |
| 监视 tick | 3 秒（与本地 ADB 的 `get-state` 同频） | `get-state` + 一次 `adb shell true`（端到端往返）→ 归因 → 写状态 → 干预检测 → 退避 | 是，唯一写者 |

归因（详见 `internal/core/manager_channel.go` 的 `channelVerdict`）：

| 隧道 | 端到端 | 结论 |
|---|---|---|
| 正常 | 有应答 | `online` |
| 正常 | 无应答 | `offline` +「设备在 4 秒内没有应答，ADB 可能已卡住」→ 现有 `adb connect` 退避 |
| 静默 | 无应答（或设备本来就不通 / 待授权） | `tunnelLost` +「Tailcat 通道已断开，正在重建通道」→ 重建整条通道 |
| 静默 | 有应答 | 不动（探活走 DERP，数据可能走直连；只有探活无响应不算掉线） |

**为什么不能用 `Client.Ping`**：它等的是 `meowWait` 这个 channel，而后者由 `sync.OnceFunc` 只关一次——首次握手成功后 `Ping()` 永远立即返回成功，对端早死了也照样绿。只有 `DiscoPing` 是每次真实往返。

重建顺序：停掉任务 / Logcat / 资源采样（它们读的是死通道）→ 关旧 listener 与活跃连接 → `adb disconnect <旧 serial>` → 新 `ForwardConn` → `adb connect <新 serial>` → 轮询 `get-state`。通道自己活回来时**不重建**，下一轮 `get-state` 直接决定状态。重建失败沿用 6 次退避，耗尽后停在 `tunnelLost` 并提示「Tailcat 通道重建失败，请检查网络后重新连接」。

### 7.2 本地 ADB 直连

```go
DirectADB    bool   `json:"directADB,omitempty"`
DirectTarget string `json:"directTarget,omitempty"` // "192.168.1.20:5555" 或 "emulator-5554"
```

- 不建 Tailcat 通道、不加载身份、不碰 DERP（`forwarder.Open` 一次都不调用），**也不读凭据库**：`Connect` 在直连时不解析 Tailcat 地址，否则会以"没有有效连接凭据"提前失败。
- `RemotePort` 对直连无意义，保存为 0；加载时若发现"有 `directTarget` 但没有 `directADB`"（旧数据或半途保存），自动按直连处理并把残留字段归零。
- 目标含 `:` → 视为网络设备，先 `adb connect <target>`；否则视为 USB/模拟器序列号，直接当 serial 用。
- 之后的监视、退避、任务、干预检测、断开清理全部复用同一套代码——`runtimeState` 里 `conn` 可为 nil，serial 独立存放。
- 断开时，网络目标会 `adb disconnect`，USB 序列号不会（它从没被 "connect"）。

表单里是两态 radio（`● 通过 Tailcat 转发` / `○ 本地 ADB 直连`），默认 Tailcat。

校验两侧一致：空值、"含空格或换行"、以及**把 `tc...` 填进直连框**都会被拒并给出对应提示。

---

## 8. 外部干预检测

Swift 版对"用户在本机 adb 里动了我们的连接"是无感的：它只会看到 `get-state` 失败，然后默默重试、甚至替你连回去。Go 版把它变成显式待办。

### 规则（纯函数 `DetectInterference`）

| 规则 | 条件 | 含义 |
|---|---|---|
| `serialDetached` | listener 活着、本会话 serial 不在 `adb devices -l` 里 | 用户执行了 `adb disconnect 127.0.0.1:P` |
| `portChanged` | serial 不在表里，但表里出现另一个 `127.0.0.1:P2`，其 `model` + `device` 与会话记录一致 | 同一台设备被别的程序映射到了新端口（P2 只作线索展示，**不接管**） |
| `portDrift` | 当前监听端口 ≠ 配置的 `preferredPort` | 我们自己的入口端口变了 |
| `serverRestart` | 3 秒窗口内两台以上设备的 serial 一起消失 | 多半是 `adb kill-server`：一条聚合提示，文案只说「N 台设备的本地 ADB 入口同时消失」，不断言原因 |
| 不报 | `offline` / `unauthorized`，或拿不到设备身份 | 设备侧问题，走原有退避 |

`portChanged` 必须设备身份匹配才报——两台同型号车机同时在线时，宁可少报也不能把 A 的端口当成 B 的。

### 命中后

1. **先**把受影响的每台设备置 `needsAction` 并停止它的自动重试与监视重连，**再** `notify()`。顺序不能反：`retryOffline` 同一轮就跟着跑，晚一步就会替用户 `adb connect` 回去（红线）。
2. 记一条 `Attention{DeviceID, DeviceIDs, Kind, Serial, DetectedPort, Detail, DetectedAt}`；同类事件只留一条，Ack 之前不重复弹。
3. 3 秒窗口内的第二台、第三台不新建条目，而是把已有那条升级成 `serverRestart`（`DeviceIDs` 追加、`Detail` 重写）。首台设备仍单独记 `serialDetached`：单台断开永远是原行为。
4. 事件消失（serial 回来且 `state=device`）自动清除。

### 对话框

- 只要还有未确认的干预就绘出对话框，**每帧重建**（MyGo 的视图是状态的函数：只画一帧的对话框下一帧就不存在了，按钮也就点不到）。
- 一次一条：`Attentions()` 里按「首要设备」各算一条，聚合后整队设备仍只占一条。
- 单台时的三个动作：**重新连接**（沿用原端口策略）/ **改用其他本地端口**（`SwitchPort`，可选记住为新偏好）/ **稍后处理**（保持 `needsAction`，侧栏可点开重弹）。
- 聚合时的两个动作：**全部重新连接**（`ReconnectAll`，逐台 `Connect`，已经在线的跳过，单台失败只进日志）/ **稍后处理**。端口切换在这里没有意义——服务重启不是某一台的端口问题。

---

## 9. 设备操作与任务

任务（`Task`）＝一条后台 adb/scrcpy 命令。启动时**快照** serial + adb 路径 + generation，所以切换侧栏、甚至重连都不会让老任务打到新设备上：

- 启动前校验一次目标（不满足就拒绝，不产生任务）；真正执行前再校验一次（`get-state` 必须 `device`）。
- 输出经 `Redactor` 去凭据，尾部保留 32 KiB；历史保留最近 100 条（只裁已完成的，运行中的永不裁）。
- 重连/断开/删除设备会取消并**等待**该设备正在跑的任务（每个任务有 done channel）。
- 屏幕控制（scrcpy）：`--max-size=1280 --video-bit-rate=4M --max-fps=30`，`ADB=<adb 路径>`，超时 24 小时。
- 支持的入口：安装 APK、上传、下载（先选本地目录）、Shell 单条命令、终端、屏幕控制、链路探测、刷新设备信息（5 个 getprop 字段）。
- **logcat 流不是任务**：`Manager.StartLogcat` 走 `Runner.Start`（长寿进程 + 管道回调），有自己的 5000 行环形缓冲、自己的启动/停止语义（一个设备一条流，离开页面即停），不进任务面板、不进 `history.db`、不设超时。理由：任务模型的三件套（超时、32 KiB 输出上限、历史落盘）对一条每秒几十行的流都不成立。

---

## 10. 平台适配

| 能力 | macOS | Windows | Linux |
|---|---|---|---|
| 凭据库 | Keychain | Credential Manager | Secret Service（不可用则内存 + 启动提示） |
| 配置目录 | `~/Library/Application Support/TailcatManager` | `%AppData%\TailcatManager` | `${XDG_CONFIG_HOME:-~/.config}/TailcatManager` |
| adb 发现 | `/opt/homebrew/bin`、`/usr/local/bin`、`~/.local/bin`、Android SDK、PATH | PATH+PATHEXT、`%LOCALAPPDATA%\Android\Sdk\platform-tools`、scoop/`chocolatey`/winget links | unix 列表 + `/snap/bin`、`/usr/lib/android-sdk/platform-tools` |
| 组件安装 | brew（adb → `install --cask android-platform-tools`） | winget（`Google.PlatformTools`）；scrcpy 无包 → 提示手动 | apt / dnf / pacman |
| 进程终止 | 进程组 SIGTERM → 2s → SIGKILL | `taskkill /T /F` | 同 macOS |
| 终端 | Terminal.app + 临时 `.command` | `cmd.exe /c start` 新窗口 | x-terminal-emulator → gnome-terminal → konsole → … |
| 单实例 | `mygo.App.RequestSingleInstanceLock` + `OnSecondInstance` | 同 | 同 |
| 唤醒 | 轮询兜底 | 轮询兜底 | 轮询兜底 |

---

## 11. 界面层

- 窗口：`onevra/source/shells/sidebar`（可折叠侧栏 + 内容区），主题 `theme.Onevra`。
- 侧栏用满 shell 的三个槽位：`Left` = `HeaderHeight` 上内边距 + `ui.Scroll` + `components.Accordion`（我的设备 / 临时设备，标题带数量）；`LeftToolbar` = 固定底栏（通道数、工具健康、新建临时连接）；`Content` 同样以 `HeaderHeight` 起头。行式元素一律 `FillWidth()`——`Fill()` 会同时占满高度。
- 内容区分页由 `ui.Router` 驱动：`/devices` 是设备列表页，`/devices/{id}` 是设备页（顶部 `components.Breadcrumbs`），侧栏点击与面包屑都是 `Router.Push`，路由是选中状态的来源——进入某页即选中该设备。详情页的编辑入口与终端页都在设备页上。
- 侧栏不参与路由，只负责导航；设备列表页显示无选中设备。
- 顶部窗口操作只在列表页出现；设备页只保留设备自身的动作。
- 终端页用 `github.com/egoist/mygo/plugins/terminal`（libghostty-vt，运行期加载，无 cgo）。两种模式：**设备 Shell** 已连接时命令是 `adb -s <serial> shell`；**ADB 命令**按行执行任意 adb 子命令，走 `Manager.RunADB`（复用任务机制：超时、脱敏、限流、历史）。未连接时两种模式都挂一个 `lineConsole`（内存 `io.ReadWriteCloser`），它在终端里打印「设备未连接」、本地回显输入、回车时不执行而是打印原因并弹错误提示。
控制台按「设备 + 连接状态 + 模式」缓存；页面卸载（`Element.OnUnmount`）或程序结束（`Terminal.Done`）时关闭并重建，避免出现 `[Process exited]` 的死终端。
- 布局槽位、页面路由、内嵌终端、提示机制、线程与锁的细节见 [`ui-and-console.md`](ui-and-console.md)。
- 视图是**状态的函数**：`ViewModel` 持有选择、表单草稿、对话框开关，管理器是唯一事实来源；`Changed()` → `Invalidate()`。
- 组件映射：`components.Text/Button/TextBox/Switch/Tabs/Table/Dialog/Icon`、`lucide` 图标、`ui.Column/Row/ButtonBase`。
- 弹窗（编辑设备、上传下载、工具设置、连通测试、外部干预）用 `components.Dialog` 内联渲染，不是独立系统窗口。
- 侧栏底部常驻工具健康：`adb` 不可用会给「安装」按钮；`scrcpy` 标为可选。
- 托盘菜单随状态重建：每台设备一个子菜单（连接/重连、断开、关闭临时设备）+ 断开全部 + 退出；关闭主窗口只隐藏，连接继续。
- `--demo`：假 Runner（不执行命令）+ 假 Forwarder（直接给出端口），不读配置、不碰凭据库，可完整走通界面与任务面板。

---

## 12. 安全设计

| 关注点 | 做法 |
|---|---|
| 凭据不外泄 | `tc...` 只存系统凭据库；配置文件、日志、任务输出、tailcat `Logf` 全部经 `Redact`/`Redactor`；脱敏按行缓冲，**跨读切断的凭据也不会漏半截**；单行超 32 KiB 整行丢弃（避免把凭据尾巴当普通文本显示） |
| 文件权限 | 配置目录 0700、文件 0600；身份目录 0700、私钥 0600；每次读取后重新 chmod 修正 |
| 符号链接 | 配置目录/文件、身份目录/文件、地址簿根目录全部拒绝跟随符号链接 |
| 身份不可静默更换 | 文件存在即复用；损坏 → 报错并保留原文件；生成走 `O_CREATE|O_EXCL`；同名额文件锁（flock / LockFileEx）保证并发只生成一次 |
| 私钥不进日志 | 只记录身份文件路径与 `nodekey:` 公钥；私钥仅在进程内存中给 tailcat 客户端使用 |
| 命令参数 | 不拼 shell 字符串；adb/scrcpy 一律 argv 传参；终端用单引号转义 |
| 历史库 | 只存任务/日志/连通结果，绝不含 `tc...`、私钥；库文件 0600；删库无副作用 |

---

## 13. 测试策略

```
gofmt -l .                    # 必须无输出
go vet ./...
go test -race ./...
go test ./internal/compat/    # 第三方 API 契约
```

- **core**：全部依赖注入假实现（假 `Runner`、假 `ChannelOpener`、假 `Prober`、假 dialer），不启真进程、不连网、不碰凭据库。`-race` 干净。
- **进程层**：用**重新执行测试二进制**的方式（`TestMain` + `CORE_RUNNER_HELPER` 环境变量）测真实管道、真实退出码、真实信号——覆盖双管道合并、UTF-8 跨读切断、1 MiB 尾部截断、超时、取消、进程树终止。
- **视图层**：mygo `ui.NewTester` 无窗口渲染，按文本查找并点击，断言"关键文本存在 + 关键按钮可点"。
- **平台层**：纯函数优先（安装参数、终端转义、`adb devices -l` 解析），需要真 OS 的用 `t.Skip` + 环境变量开关。
- **契约**：`internal/compat/compat_test.go` 用编译期断言锁住 mygo / onevra / tailcat 共 40 余个 API，上游改签名 CI 立刻红。

用例分布（127 个）：脱敏与模型、配置与凭据、身份与锁、进程执行、DERP、转发、探测、状态机、设备管理、任务、连通测试、安装器、干预检测、表单校验、视图。

---

## 14. 构建、体积与依赖

| 依赖 | 版本 | 说明 |
|---|---|---|
| Go | 1.27.3+ | mygo 与 tailcat 都要求 |
| `github.com/egoist/mygo` | v0.9.1 | 纯 Go GUI（webview 或原生 UI） |
| `github.com/oneo-me/onevra/source` | v0.2026.18 | 其 go.mod 钉 mygo v0.7.4，实测 v0.9.1 可用 |
| `github.com/tailscale/tailcat` | v0.7.0 | 传输层；`@latest` 即此版本 |
| `tailscale.com` | `v1.103.0-pre.…` | tailcat 的传递依赖（pre-release，已锁进 go.sum） |
| `modernc.org/sqlite` | v1.62.0 | 纯 Go SQLite，无 cgo |

体积（Windows/amd64）：

| 构建 | 体积 |
|---|---|
| 默认 | 46.9 MB |
| `-ldflags "-s -w"` | **32.5 MB** |
| 其中 tailcat 客户端面 | ≈ 28 MB（交付前） |
| 其中 SQLite 驱动 | ≈ 4 MB |

交叉编译耗时：首次 ~13 s/平台，增量 1–2 s。`CGO_ENABLED=0` 下 linux/amd64、darwin/arm64、darwin/amd64、windows/amd64 全部可构建。详见 [`build-notes.md`](build-notes.md)。

---

## 15. 设计决策记录

执行过程中做出的、偏离原计划或计划未覆盖的决定（每条都附带"如果错了"的代价）：

| 主题 | 决定 | 代价 |
|---|---|---|
| 传输层 | 用 tailcat 库而非外部进程 | 私钥进进程内存；体积 +28 MB |
| 兼容性 | 不做 Swift 数据迁移、不做 tailcat-adb 地址簿导入 | 老 CLI 用户需手输一次地址 |
| 状态数 | 7 → 8（新增 `needsAction`） | 侧栏多一种颜色/文案 |
| 连接调用 | `Connect`/`Disconnect` 同步，界面在 goroutine 调 | 渲染线程不可直接调 |
| 断开顺序 | 先关通道再 `adb disconnect` | 与 Swift 相反，未观测到问题 |
| 端口就绪 | 绑定成功即就绪，无 5 秒等待 | 无 |
| 进程终止 | Windows 用 `taskkill /T /F`，非 Job Object | 极少数抗 taskkill 的进程会活到重启 |
| 身份 | 进程内生成/读取，格式与 CLI 一致 | CLI 若改格式需转换器 |
| 表单呈现 | `components.Dialog` 内联，而非独立 sheet | 对话框不能拖出窗口 |
| 终端长命令不折行 | 设备 Shell 用原样的 `adb shell` 启动，行编辑器、历史、补全、光标都归设备端；不注入历史、不改渲染、不写设备文件 | 比面板宽的命令被 mksh 横向滚动、行尾出现 `<`；关掉编辑器能折行但会丢掉历史，应用自己记历史实测更差（见 `docs/ui-and-console.md` §5.5） |
| 连接方式开关 | 两态按钮当 radio（未用 `components.Radio`） | 纯样式，可替换 |
| 直连目标存放 | 配置文件中（非凭据库） | 若把设备 IP 当秘密则写在 0600 文件里 |
| 历史库 | 独立 SQLite，配置/凭据/私钥不动 | 体积 +4 MB，多一个排障时要删的文件 |
| 历史写入 | 单写协程 + 队列，失败不影响主流程 | 极端情况下最后几条历史可能丢 |
| 干预检测 | 跑在监视循环里，而非独立 3 秒扫描 | 检测延迟 = 监视间隔 |
| 干预类型 | 只实现 3 种（`serialDetached`/`portChanged`/`portDrift`） | `adb kill-server` 会表现为多条提示 |
| 契约测试 | 断言放在 `_test.go` 里（零二进制体积） | 只由 `go test` 触发 |
| GPU 使用率 | 只读厂商 sysfs（kgsl/devfreq/MTK），读不到就标「不可用」，不做估算 | 多数设备 GPU 列显示「不可用」；逐进程 GPU 未实现 |
| 表格组件 | 全部换成 myGo 的 `ui.Table`，经 `internal/app/table.go` 的 `tableCard` 建（边框、定高、标签都在这一个函数里） | onevra 的 `components.Table` 自己不滚动、要套 `ScrollView`，而我们套的是竖滚容器：列一调宽，最右列的调整抓手就裁在可视区外且没有横向滚动能过去。换成 `ui.Table` 后表头与行在同一个横向滚动区里，抓手跟着列走。代价：失去斑马纹与中性选中色（选中改强调色）；行级点击要经 `ListState.Selected` + `Changed()`，不能再靠 `TableRow.Clicked()`；排序由页面按 `ListState.Sort` 自己算 |
| 应用名与图标 | 用 `pm path` + `unzip -p` 只取 `AndroidManifest.xml`/`resources.arsc`/图标，`apkparser` 解析；没有 `unzip` 才回退整包；默认不解析，由用户按行或点刷新触发 | 自适应图标（XML 矢量）拿不到位图时退回首字母头像；依赖设备的 `unzip` |
| 应用信息缓存 | 7 天有效期 + 包名/apk 路径/size/mtime 键，过期仍显示旧值并后台重抓 | 应用原地更新后最多 7 天内仍显示旧名字（或用户手动刷新）；`appmeta/` 目录 100 条 ~64 MB 上限 |
| 采样范围 | 单次 `adb shell`（只用 shell 内建命令）输出全部进程 + `/proc/stat`，2 秒一轮；CPU/GPU 型号连上后只读一次；读数保留到断开连接 | 一次采样约 1 秒、几十 KB；页面隐藏即停止采样，但不清空读数 |
| 设备文件浏览 | 一个目录一次 `adb shell` 的 toybox `stat -c` 往返，**不建任务、不进历史**；结果按「设备+路径」缓存在 `Manager`，断开连接时清空；单目录上限 2000 条并标注截断 | 日志页看不到「读了哪个目录」，排查只能靠复现；设备没有 toybox `stat` 时该页不可用（不做 `ls -la` 兜底解析，两个解析器早晚不一致） |
| 文件页状态归属 | 每个设备的浏览状态（目录、树、表格）记在**一次连接**上：`Session.ConnID` 变化即重置到 `/` | 进入文件页要多点一层；换来"不继承上一次连接/另一台设备的目录"。选 `/` 而不是 `/sdcard`，是因为后者看起来就是"记住了上次的目录" |
| 连接切换中的目录读取 | `ErrDeviceNotReady` / `ErrCancelled` 视为过渡态，不写进页面的失败缓存，连接恢复后自动重读 | 多一个哨兵错误，要靠它区分临时与真实失败（没有权限、目录不存在、超时仍然保留「重试」） |
| 设备路径选择 | 与文件页共用 `fileBrowser`（面包屑 + `tableCard` + 行激活规则），但每台设备各有一份 `filePaneKey{device,pane}` 状态 | 每设备多一份树/表状态（几十 KB）；换来"选路径不会把用户正在看的页面顶掉" |
| 传输/安装进度 | 进度放在**发起它的那个弹窗**里（表单 → 浏览目录 → 运行 → 结果），共用 `taskprogress.go` 的 `batchSnapshot` + `progressBlock`；结果每帧从任务列表读，不存阶段 | 关窗后任务还在跑、要回「日志」页找它（所以 `取消` 与关窗是两个按钮）；进度条依赖 adb 打印 `[ nn%]`，安装从不打印，只能给不确定进度 + adb 最新一行输出 |
| 传输路径默认值 | 上传远端默认 `/sdcard`，本地必须现选；下载两端都必须现选 | 想推到 `/` 或 `/data/local/tmp` 的用户要改一次路径 |
| 文件时间戳 | 只显示修改时间，**不显示创建时间**（不解析 `%W`） | Android 多数文件系统没有 btime，删掉这一行而不是让它几乎永远显示「—」 |
| 保存 APK | 只导出 `pm list packages --user all -f` 报出的 base.apk，**每次问保存目录、不设默认**，重名自动加 ` (n)` 不覆盖；进度优先用 `adb pull` 的 `[nn%]`，没有就退回「本地字节/远端字节」，都没有就不确定进度 | 拆分包（split APK）导出的文件单独不可安装，弹窗里写明；只带回车、不带换行的进度行要等任务结束才被脱敏缓冲放出，那时只剩字节进度 |
| 安装到指定用户 | 保持 `install -r`，另加 `--user <id>`；用户列表用一条 `pm list users; am get-current-user` 读，读不到就退回今天的命令并在弹窗里说明 | 实测 platform-tools 34（adb 1.0.41）会转发 `--user`；更老的 adb 若静默丢弃该参数，安装会落到默认用户而不报错。没有走「先 push 再 `pm install`」：那要两个任务或一条新的执行路径，换来的是能报出「参数不被支持」 |
| 打开目录 | 另加一个可见窗口的派生函数 `VisibleCommand`：只保留进程组，不带 `CREATE_NO_WINDOW`/`HideWindow` | `explorer` 以隐藏方式启动时，已有资源管理器窗口的情况下只转发请求、不显示窗口，用户看到的是「点了没反应」；代价是多一个派生函数，`TestProcessesAreSpawnedOnlyByCommand` 仍需保证只有 `platform` 能造进程 |
| 上传/下载 | 走 `BeginADBTask`（可取消、日志页可见、进历史），与静默的目录读取分开 | 一次 push/pull 会在日志页留一条任务记录；换来的是超时、脱敏、目标双校验都是免费的 |
| 统一日志 | **SQLite 是日志的唯一真相**：`logs` 表存应用与通道行，任务仍以 `tasks` 为准，查询时 `UNION ALL` 合成一条时间线；页面不再读 `Session.Logs` | 界面比事件慢一个队列周期（毫秒级），`--demo` 必须自带内存版 recorder/reader；换来重启后可查、可搜，且不必维护"内存 + 库"两段拼接 |
| 日志表迁移 | 新增 `logs` 表，用 `PRAGMA user_version` 0→1 把 `channel_logs` 复制一次；旧表保留、不再写 | 多一张表、多一次迁移；换来老数据零风险：只读、不删、不重复插入 |
| DERP 节点预览 | 详情页的抓取只影响界面，不改设备配置；结果只在内存、不落盘 | 用户可能误以为这里刷新就等于设备换节点；每次打开详情都要重新下载 URL 节点 |
| DERP 预设的删除 | 只按"是否有设备在用"（含临时设备）判断，由 core 拒绝而不是禁用按钮 | 按钮状态不会随托盘/其他页面变化而过期；换来拒绝理由永远是最新的，且要删先改设备 |
| 节点可用性 | 每个节点两条独立探测：HTTPS `https://<HostName>:<DERPPort 或 443>/derp/latency-check`（2xx 才算通，证书名按 `CertName`，含 `sha256-raw:` 指纹）与 STUN binding request（`STUNPort`，0 即 3478，-1 表示没有）。「可用」只由中继通道决定，STUN 结果单独显示；自动每 5 分钟跑一轮（`main.go` 里的 `RelayProbeInterval`），8 并发、一轮 2 分钟封顶，结果只在内存 | 应用开着就每 5 分钟向各节点与 tailcat 的节点列表各发一轮请求（每个 URL 预设下载一次地图 + 每节点两个包），不打开 DERP 页也照发；用户可能把列表里的数字当成本地缓存的结论，所以每处都并排写「上次检测」时间。代价：`IPv4`/`IPv6`/`STUNTestIP` 不读（只按 `HostName` 解析），超大地图（128×32 节点）跑不完预算，剩余节点显示「未检测」 |
| 通道判活 | 不信任 `adb get-state`：2 秒一次 `DiscoPing` 记「连续无响应」，3 秒一次端到端 `adb shell true`；两层都不答判 `tunnelLost`，只有端到端不答判 `offline`，只有探活不答（数据通路仍通）不动状态 | 每设备每 2 秒一次 disco ping（`DiscoPing` 还会顺带发一个 TSMP ping 触发直连发现）、每 3 秒一个 adb 进程与设备上一个 shell 会话。`DiscoPing` 走的是 magicsock 路径，只能证明「对端 magicsock 活着」，数据通路要靠端到端往返；`get-state` 的缓存不可信这条写进注释，否则以后有人会把端到端那一半去掉 |
| 徽标与文字同行 | `components.Badge` 内部 `AlignSelf(Start)`，在表格单元格里会贴顶；统一经 `internal/app/table.go` 的 `cellBadge` 包一层居中行 | onevra 那个语义在段落里是对的（徽标贴文字顶部），不能改第三方；代价：每次用徽标都多一层容器，忘了包就回到用户截图里的样子 |
| 用词 | 界面统一叫「DERP 节点」，不出现「官方」：默认节点是 tailcat 的公共文件，本应用不替它表态 | 用户可能不知道「默认节点」背后是 tailcat.dev 的公共节点；换来不误导、不越权 |
| 日志搜索 | `LIKE '%kw%'`，不建 FTS5 trigram 索引 | 5 万行以上明显变慢，只能靠 30 天 / 5 万行保留期与时间范围兜住。实测（`modernc.org/sqlite` v1.62.0，bundled SQLite 3.54.1）trigram 可用，但日志体积翻倍、要手动同步，而且**少于 3 个字的查询用不到索引**——用户搜「失败」正是 2 个字 |
| 日志保留 | 30 天 / 5 万行，打开时与每 1000 次写入清理一次；清空后不 `VACUUM` | 用户查不到更早的记录（硬编码、无设置项）；`history.db` 不会变小但空间会复用，换取清空瞬时完成 |
| 应用级日志 | 只把 **error / warn** 入库，成功提示（`Notify`）不入库 | 用户看不到"我点过什么成功操作"；换来日志页不被「已复制」这类噪声淹没 |
| 清空范围 | 只删 `logs`，不动 `tasks`；级别与关键词不参与删除范围 | 用户可能以为"清空日志"把任务也清了；对话框里写明，且任务输出是排查依据 |
| 根一级的叫法 | 标题栏首级面包屑叫「首页」，侧栏的设备分组仍叫「我的设备」 | 同一个词在两个槽位会互相误导：首级下面已经有缓存、DERP、日志、工具设置四个非设备页面。代价：设备列表页返回按钮仍写「返回我的设备」（它确实回到设备列表） |
| 管理页的选中态 | 进管理页时 `Selection` 清空（`dropSelection`），并先把当前设备交给 `CacheDevice` | 侧栏高亮的设备会被读成"页面上的数据属于它"。代价：`Selection` 不再是"上次看的设备"，缓存页的"继承"变成一次性的显式交接 |
| 工具设置的形状 | 改成独立路由页（`/manage/settings`），入口只在侧栏页面列表；底栏只留工具健康状态 | 弹窗在"要对照侧栏健康行修改路径"时挡住目标，且与同一个页面里已有的一致性入口两处分叉。代价：少了一个从底栏直接打开设置的快捷方式 |
| DERP 页的分区 | 上半部（新建 / 默认节点）固定，下半部预设 + 最近用过合成一个框滚；预设表用 `tableOptions{Fit: true}` 按行数撑满 | 有几十条预设时，若整页滚动，"我在哪个节点上"会随滚动消失；`Fit` 让表格自己不再滚，由外层框统一滚，与"表格不套滚动容器"的旧规则相反。代价：嵌套滚动；`Fit` 会一次建出所有行，所以只用于行数有上限的列表 |
| logcat 流 | 独立的 `LogcatStream`（`Runner.Start` + 5000 行环形缓冲 + 本机过滤），一个设备一条流，离开页面即停；不进任务面板、不进历史库 | 级别/标签/关键词的过滤都在本机做，V/D 行照样从设备经 Tailnet 传过来，刷屏设备会占带宽（升级路径是给设备加 `*:W` spec，代价是切换级别要重开进程）。流结束不自动重启，用户要手点「重新开始」 |
| logcat 的停止 | 停进程不在渲染线程上做：`LogcatStream.Close()` 只取消上下文并把 `Proc.Stop` 丢给 goroutine；只有 `Manager.Shutdown` 用 `CloseAndWait` 等它 | Windows 上 `taskkill /T /F` 实测约 0.8 s，同步调就是切页卡 1–2 s。代价：流关闭后进程还可能活着几十毫秒，同一设备快速来回切页会短暂有两条 adb（各自的缓冲互不影响） |
| logcat 的进程名 | 标签下面显示 PID 对应的进程名：页面可见时每 10 秒一次 `adb shell ps -A`（静默读，不建任务、不进历史），`Manager.processNames` 按设备缓存，断开连接清空 | PID 会被回收，10 秒内的标签可能是旧进程；设备不认 `ps -A` 时只少这一行。代价：一个每 10 秒的 adb 往返 |
| logcat 的规模上限 | 环形缓冲 30000 条且最多 16 MB（两条线谁先到就从最早的一端丢）、单行 8 KiB 截断；缓冲里有多少就显示多少，没有第二道上限 | 高流量设备（几分钟几万行）仍会丢最早的条目（设备自己的缓冲区里还有，重开可再 dump 一次；要长期留证用「导出…」）；换来内存有硬上限：30000 条短消息约 5 MB，一堆超长行也不会超过 16 MB。实测每次刷新（过滤 + 拷贝整环）30000 条约 1.2 ms（无关键词）/ 6.2 ms（两个关键词），按 100 ms 节流最坏约 6% 单核 |
| logcat 的入口命名 | 页面就叫「Logcat」，与「日志」（§14 的历史时间线）并列 | 界面里多一个英文词；换来两个日志页面的区别一眼可辨：一个是历史与搜索，一个是此刻的流 |
| `Fit` 的行高 | `Fit` 把每行钉成主题的最小行高（`ListState.RowHeight`），表高 = 表头 + 1 DIP 分隔线 + 行数 × 行高 | 第一版用"每行至少的最小高度"去估表高，而带按钮的行实际更高，每行差一两像素，13 行就差到下 20 多像素：最后几行落到表格自己的滚动条后面（用户截图发现）。第二版行高对了，但漏了表头下面那 1 DIP 分隔线，表格仍差 1 像素、在右边缘画一条滚动条盖住「删除」。代价：`Fit` 的行比自然排版略紧，且它会写 `ListState.RowHeight`，页面不要再自己设 |

| 多设备干预的聚合 | 每设备 ticker 各自发现「自己的 serial 从 `adb devices -l` 里消失」，3 秒窗口内的事件合成一条 `AttentionServerRestart`：首台设备的条目升级（`DeviceIDs` 追加、`Detail` 重写），其余设备不新建条目。文案只说「N 台设备的本地 ADB 入口同时消失」，不断言原因 | 启发式：3 秒内用户手动断开两台也会被读成一次服务重启；反过来，"adb kill-server 后某台设备晚 4 秒才被 ticker 发现"会分成两条。换来不动每设备一条 ticker 的现有结构，也不用全局监视循环 |
| 聚合成员用扫描而不是索引 | `attentionForLocked` 在 `m.attention` 里找 `DeviceID` 或 `DeviceIDs` 命中的条目，不维护 `id → 首要 id` 的映射表 | 每次判断 O(attention 数)，最多几台设备，可忽略。换来没有第二份真相：`AckAttention`/`SwitchPort`/`pending` 判定都只删一处，不会漏（计划原本的映射表代价栏自己写着"容易漏"） |
| 聚合的确认 | 不做额外的一次全局 `adb devices -l`：触发升级的那次探测本身就是全量输出（判它为何消失用的就是这份） | 少一次进程与一个可能的竞态。代价：两秒内两个用户在终端里各 `adb disconnect` 一台，会被合成一条 |
| 干预弹窗每帧重建 | `AttentionDialog` 只要还有 attention 就每帧重建（`AttentionOpen` 置真），没有 attention 才不画 | MyGo 的视图是状态的函数：只画一帧的对话框下一帧就不存在了——曾经就是这样，弹窗一闪而过、按钮点不到（`TestAttentionAggregatedDialogOffersReconnectAll` 之前只断言首帧文本，看不出来）。代价：每帧重建的成本（一个对话框） |
| 「ADB 命令」的续行与 `shell` 参数 | 续行在输入层（`lineConsole`）合成一条逻辑命令，历史一条逻辑命令一条记录；第一个词是 `shell` 时，它后面整段原文作为**一个**参数交给 adb，**不**逐词加引号 | 引号、通配符、重定向的解释权归设备端 shell，与本应用无关。代价：我们不再对 `shell` 之后的内容做任何词法处理（`"a\"b"` 这类写法只能改用单引号），换来一条不用维护、也不会在某个字符上出错的转义规则——逐词加引号的方案等于在本机重写设备的词法，且会顺手改掉用户写的通配与重定向。非 `shell` 子命令才切词，且反斜杠不转义：Windows 路径 `C:\tmp\a.apk` 必须原样到达 adb |
---

## 16. 已知缺口与后续工作

1. **真机联调只做了一半**（2026-11-19，明细见 `docs/verification.md`）：USB 直连、本地网络直连、`adb disconnect` 后的「等待处理」已在真机模拟器上跑通（`internal/core/live_adb_test.go`，默认跳过）。**没验的**：Tailcat 对端的真链路、设备未授权、端口变化、scrcpy、两台设备同时在线、`adb kill-server` 的多设备聚合（本机只有一台设备）。安装包能打（`go tool mygo build`），但还没有人在别人的机器上装过。
2. **发布签名与公证未做**：三平台产物都有了，但 macOS 只有 ad-hoc 签名（Gatekeeper 会拦），Windows 安装器没有代码签名，Linux 包没有签名。
3. **`listenerLost`** 尚未实现（需要监听器健康探测）；`adb kill-server` 的聚合提示已实现（见 §15「多设备干预的聚合」）。**通道静默失效已经覆盖**（见 §15「通道判活」），所以 `listenerLost` 剩下的范围只有「本地 listener 被外部关掉」这一种。
4. **逐进程 GPU 未实现**：`GPUSample.PerProcessAvailable` 恒为 false，只有整机 GPU 使用率。
5. **文件页只读**：没有删除、重命名、新建目录、文件内容预览与多选批传；超过 2000 项的目录要靠进入子目录查看。
6. **DERP 节点探测的间隔写死在 `cmd/tailcat-manager/main.go`**（5 分钟），设置页里不能改；`IPv4` / `IPv6` / `STUNTestIP` 这三个「强制地址」字段不读，探测只按 `HostName` 解析 DNS。自建节点需要把它们写进 `HostName`（或配 `CertName`）。
7. **默认节点列表每轮都会被取一次**（探测用，仍然只进内存）：tailcat 的 `derpmap.json` 打不开时，列表的默认节点行显示「检测失败」，但预设的探测不受影响。

---

## 17. 关键文件索引

想快速理解某一块，按这个顺序读：

| 想了解 | 读这个 |
|---|---|
| 整体装配 | `cmd/tailcat-manager/main.go` |
| 状态机与监视循环 | `internal/core/manager.go` |
| 转发与端口 | `internal/core/forwarder.go` |
| 身份与锁 | `internal/core/identity.go`、`internal/platform/lock_*.go` |
| 探测 | `internal/core/pinger.go`、`internal/core/reachability.go` |
| 设备增删改（含直连） | `internal/core/manager_devices.go` |
| 任务与操作 | `internal/core/manager_tasks.go` |
| 外部干预 | `internal/core/attention.go`、`internal/app/attention.go` |
| 历史 | `internal/history/sqlite.go`、`internal/core/history.go` |
| 界面结构 | `internal/app/state.go`、`internal/app/detail.go` |
| 设备详情页与资源页 | `docs/device-detail-page.md`（采样脚本、进程分组、应用信息缓存、页面优化清单） |
| 资源采样与应用信息 | `internal/core/sample.go`、`internal/core/procfs.go`、`internal/appmeta/` |
| 表单与校验 | `internal/app/editor.go`、`internal/app/transfer.go` |
| 第三方契约 | `internal/compat/compat_test.go` |
| 真机验收记录 | `docs/verification.md`；可选的 `internal/core/live_adb_test.go`（不设环境变量即跳过） |
| 计划与执行账本 | `docs/superpowers/plans/2026-11-15-tailcat-manager-go-port.md`、`.superpowers/sdd/<plan>/progress.md`（git-ignore，本地保留） |
