# Vilox 最终产品架构

这是最终目标架构和删除清单。它不承担旧版本兼容，不保留两套执行器，也不
把过渡 adapter 当成产品能力。当前实现必须按本文收敛，未达到的部分保持
未完成状态，不用包装层伪装成完成。

## 产品入口

```text
Vilox Studio / CLI / MCP
            │
            ▼
      @vilox/wright
  test · Locator · expect · Agent
  plan · explore · replay · report
            │  Engine RPC / attempt token
            ▼
        Vilox Engine
  authority · scheduler · network · evidence · verdict
       │                  │
       ▼                  ▼
 Native Executors      Network Core
 Android/iOS/Harmony   HTTP/TLS/H2/gRPC/WS/Mock
```

`@vilox/profile-bilibili` 是可选业务包。它不进入 Engine、Wright 或 Network
Core；只有项目显式设置 `profileId: "bilibili"` 时才加载。普通 UI、搜索、
抓包和 Mock 不依赖它。

## 唯一职责

### Vilox Engine（Go）

Engine 是唯一事实源和唯一写入者，负责：

- workspace、设备身份、设备 lease、准备和连接 generation；
- inputId、epoch、native receipt、unknown/fenced/reconcile；
- Network session、listener、CA、Mock binding、generation/CAS、gRPC descriptor；
- observation、flow、raw/safe evidence、retention、sealed report；
- run/attempt/plan/exploration/replay、模型预算和最终 verdict；
- SQLite WAL、原子事件、权限、MCP/CLI token 和 owner recovery。

Engine 不读取旧数据库、旧 CA、旧 schema、旧 report 或旧 workspace；不接管
已有 8899；不根据当前目录猜项目；不允许本地客户端绕过 Engine 写设备或网络。

### `@vilox/wright`

这是唯一公共作者包，也是唯一智能测试层。它提供：

- `defineConfig`、`test`、fixtures/hooks、Flow；
- Locator、auto-wait、expect、DOM/WebView 端口；
- Agent 的 act/query/check/watch（模型和证据均经 Engine port）；
- plan、explore、freeze、replay、batch、report；
- 源码/数据/Mock/descriptor/knowledge 快照和冻结身份。

Wright 不拥有设备、不持久化 input journal、不启动代理、不写最终报告。作者
代码在独立 attempt 内运行，所有副作用通过 Engine attempt token 进入同一条
准入和清理链。

### Native Executor

Android、iOS、Harmony 只实现平台执行窄协议：hello、observe、input、journal、
fence、diagnostics。系统身份、签名、安装、forward、Runner/UiTest 进程由 Engine
准备和回收。Native App 不提供第二状态服务、pairing ticket 或业务 verdict。

### Network Core

Network Core 只保留协议实现和数据处理：HTTP/1、CONNECT TLS MITM、HTTP/2、
gRPC unary/descriptor/typed patch、WebSocket frame、压缩、trailers、匹配和
Mock 响应。它不能自行拥有 listener、CA、session、scope 或 cleanup；这些由
Engine Netplane 调度。

## 必须删除的旧逻辑

迁移完成并有 Engine 收据后，直接删除以下代码，不留 fallback：

- `Service` 中的本地 DevicePool、DeviceSession、DeviceLock、输入/报告写入；
- `@vilox/device` 中的机器级 lease、local Store、native input journal、旧
  recovery owner；只保留协议 DTO 和实际平台适配；
- `NetworkWorker`、`NetworkRuntimePool`、旧 proxy daemon owner、旧 CA/session
  lifecycle、旧 global 代理切换；
- 旧 `src/store` 对设备/run/network 的事实写入；Studio 只读 Engine projection；
- 旧 schema reader、migration reader、兼容请求名、旧 MCP alias、旧 workspace
  fallback、旧 `8899` 接管逻辑；
- 重复的 TS verdict/evidence writer；Wright 只提交声明，Engine 依据 evidence
  计算 verdict；
- 任何 `if (engineClient) ... else oldOwner` 双路径。生产启动没有 Engine 就失败；
- 只为旧版本保留的 package、demo、helper、status App、配对/票据/心跳入口。

删除顺序固定为：先让对应 Engine RPC 和 receipt 在生产入口生效，再删旧 owner；
删完后若没有 Engine，操作必须明确失败，不能悄悄回退。

## 核心流程

### 需求到回归

```text
需求 + userPath + mock + sourceRefs + .knowledge
  → verification.submit
  → Engine 生成 draft
  → 人工/规则审查
  → case.freeze / TestPlan
  → run.start / attempt
  → observe → admitted input → receipt → post-observe
  → sealed evidence → verdict → report
```

### 抓包和 Mock

同一台或多台设备各自拥有 Engine Network binding。只看请求时只打开 capture，
不创建 Mock rule；需要 Mock 时从 Flow 生成 Draft，完成 schema dry-run、loss
report、review 后生成 revision。一个 MockSet revision 可以绑定多个设备，但
每个设备有独立 hit/response receipt。任何 listener、CA、scope、generation
冲突都 fail closed。

### 输入和停止

每个输入在 Engine 中先持久化 intent，再派发到 Native Executor。结果只有
rejected、settled、unknown；unknown 保留原 owner 和 fence，禁止重放。停止只
阻止后续输入，并等待或记录原生结算；进程退出、截图、ACK、手工确认都不能单独
解除隔离。

## 共享合同

- `Workspace`：项目、App、设备、Profile、Mock scope、knowledge roots；
- `Device`：稳定平台身份、transport、generation、readiness、capabilities；
- `Preparation`：artifact hash、签名、bootstrap、forward、process、receipt；
- `Observation`：captureSeq、App context、geometry、tree/screenshot evidence；
- `NativeInput`：inputId、payloadHash、epoch、provider/journal、settlement；
- `NetworkSession`：device、listener、CA、binding、generation、rules、closures；
- `TestPlan/Run/Attempt/Report`：definition/runtime identity、evidence refs、
  cleanup 和 verdict；
- `Engine RPC`：所有 mutating 方法有 requestId、scope、CAS 和幂等回执。

TypeScript/native bindings 必须从 `contracts/schema.json` 生成，不手写第二份
schema。所有平台、CLI、MCP 和 Studio 使用同一个 schema hash。

## 90 分验收门槛

架构达到 90 分前必须同时满足：

1. 生产 Studio/CLI/MCP 启动必有 Engine；没有 Engine 直接失败；
2. source search 能证明旧 owner、旧 proxy、旧 journal 和双路径已经删除；
3. Wright 的 test/plan/explore/replay/report 均通过 Engine attempt；
4. TS↔Go 合同测试覆盖 hold、observe、input、unknown、fence、reconcile、
   network CAS、Mock 多设备和 cleanup；
5. Engine 与三端 native 构建、模拟器、Android/iOS/Harmony 真机证据分开记录；
6. 三设备并发、USB/Wi‑Fi 断线、Runner/UiTest 崩溃、Engine 重启后恢复均有
   可核查 receipt；
7. DMG/插件/runtime 使用同一 source hash，SBOM/NOTICE 和签名边界可读回；
8. Opus 复审最终源码和实际测试收据，评分 ≥90 且 `REVIEW_VERDICT: pass`。

当前 main 的 Go Engine、Engine client、Wright/Device/Network 接口迁移属于
进行中工作；在上述门槛全部闭合前，不能称为最终完成。

## 具体迁移映射与删除门

Engine-only 生产入口的 RPC 映射固定如下；未列出的旧 operation 不得通过字符串
透传：

| main 入口 | Engine RPC | 旧实现完成后的处理 |
|---|---|---|
| `devices` | `device.list` / `device.readiness` | 删除 `LocalDeviceAllocator` 发现路径 |
| `device.execute` | `manual.open → manual.observe/input → manual.close` | 删除 `DevicePool/DeviceSession` 派发 |
| `helper.status/install` | `device.diagnostics` / `device.prepare` | 删除旧 Helper owner |
| `run.execute/regress/replay` | `run.start` / `verification.submit` | 删除 TS `RunCoordinator` 写入 |
| `exploration.execute` | `explore.start` | 删除 TS `ExplorationCoordinator` 写入 |
| `traffic.page/flow` | `network.flows` / `network.snapshots` | 删除旧 `src/store` traffic 读取 |
| `traffic.draft/update/dry-run/activate` | `network.edit/apply` + Engine evidence | 删除旧 `NetworkWorker` 激活 |
| `proxy.*` | `network.open/close/resume/ca` | 删除 `proxy-daemon.ts`、8899 默认 owner |
| `report/history` | `report.get/export` | 删除 TS verdict/report writer |

删除门必须是可机械检查的。迁移完成后，下列搜索在生产源码中必须只剩文档或
删除记录，不能再有构造、调用或 fallback：

```text
new DevicePool
new LocalDeviceAllocator
new NetworkWorker
new NetworkRuntimePool
new DeviceLock
createNetworkWorker
DeviceSession.acquire
proxy-daemon
8899
engineClient ? ... :
if (engineClient)
new VerdictEngine
new ReportBuilder
```

同时删除或重写仍依赖这些 owner 的旧测试；新增真实 Engine contract tests，不能
用旧 fake allocator 继续证明 Engine 集成。`EngineClient` 必须在握手时核对
`protocolVersion` 和 `schemaHash`，所有 TS DTO 从 `contracts/schema.json` 生成。
