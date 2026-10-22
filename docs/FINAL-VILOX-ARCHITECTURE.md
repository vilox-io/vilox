# Vilox 最终产品架构

修订：2026-10-22。本文定义目标产品、模块、对外接口、运行方式和验收边界；**不是当前代码已全部实现或验收通过的声明**。实现基线为 `main@47946cacdb0947d398cb0ee8cbd2ec7d450cd236` 及本轮开始时已有的 40 项工作区改动；本轮仅设计、调研和文档，不变更产品代码。

本文取代 [ARCHITECTURE.md](ARCHITECTURE.md) 中的装配、公共包与进程决策。旧文件作为历史设计材料，不再是第二份最终架构。[执行与证据合同](EXECUTION-CONTRACTS.md)保留细节；出现冲突以本文为准，实际已暴露 API 仍以 [schema](../contracts/schema.json) 为准。目标 API 改动必须先修订 schema 再生成绑定，不能靠文档宣称存在。

## 1. 产品与总体决定

Vilox 是智能自动化测试工作台。设备控制和网络调试是可独立使用的基础能力；智能测试在它们之上组织需求、操作、Mock、检查、证据和回归。使用基础能力不要求先创建测试、冻结用例或配置模型。

保留四种入口：Vilox Studio 的 Mac App、本机网页、CLI、MCP。原 `dev.vilox.demo` 是跨平台验收样例，不能用新的“校准 App”替代。电脑产品名 Vilox Studio / `dev.vilox.studio`，设备端 Vilox Mobile / `dev.vilox.mobile`，Go 模块 `dev.vilox/engine`，本次产品版本 `0.0.1`。

总体采用**模块化 Go 运行时、薄客户端、可选测试作者层**。完整 Studio 默认共享一个 `viloxd` 进程；Device、Network、Test 是代码和合同边界，不是三个必须常驻的服务。没有活跃测试时不启动 Node 作者 worker；没有网络会话时不监听代理、不创建 CA；没有模型任务时不加载模型连接。

```mermaid
flowchart TB
    S["Studio Mac / 本机网页"] --> API["统一操作合同与 Dispatcher"]
    C["Go CLI / stdio MCP"] --> API
    D["设备 SDK"] --> API
    N["网络 SDK"] --> API
    W["Wright 测试代码 / Node worker"] --> T["Test：计划、调度、AI、检查与报告"]
    API --> T
    API --> DC["Device：会话、观察、定位、执行"]
    API --> NC["Network：抓包、编辑、Mock、重放"]
    T --> DC
    T --> NC
    DC --> E["三端 Native Executor"]
    NC --> P["HTTP / TLS / H2 / gRPC / WS 数据面"]
    DC --> A["共享存储、证据与事件基础设施"]
    NC --> A
    T --> A
```

图中 Test、Device、Network 默认处于同一个 Go 进程。数据面不经过 Node、MCP 或模型。共享存储是基础设施，不负责指挥设备或推断业务结论。

## 2. 模块、包、安装与进程

### 2.1 职责与依赖方向

| 模块 | 独占的事实与职责 | 不能承担 |
|---|---|---|
| Device | 设备身份、准备、连接代际、物理设备占用、观察、Selector、actionability、输入回执、停止和恢复 | 用例调度、Mock 规则、模型业务 verdict |
| Network | 代理端点与连接、流量原文、编辑、Mock 绑定和状态、协议处理、重放、网络资源关闭 | 强制创建设备、依赖原生控制准备、判定整个测试通过 |
| Test | 需求与上下文快照、草稿/版本、run/attempt、矩阵调度、模型预算、检查、报告、失败复测 | 第二套设备锁/输入日志/代理 owner |
| 基础设施 | SQLite、证据字节、事务事件、授权、时钟、运行时发现与关闭 | 反向依赖 Test 或复制领域状态机 |

Device 和 Network 不导入 Test、模型或 Wright。Test 通过显式接口调用两个领域服务。设备到代理的 ADB/HDC 路由作为窄接入适配器组合，不让纯网络模块导入整套 Device。所有设备输入只经 Device 的同一条准入链；所有网络副作用只经 Network 的 owner。一个运行时内共享事务，不把模块拆成微服务再用 RPC 拼回来。

### 2.2 对外 TypeScript 包

| 公共包 | 给谁用 | 内容与运行依赖 |
|---|---|---|
| `@vilox/device` | 自写 Node 程序、Agent、二次开发者 | 设备/App/观察/Locator/操作薄门面；只需 Device 运行域，不依赖 Wright、Network SDK、Studio、模型或测试用例 |
| `@vilox/network` | 抓包/Mock 工具和 API 测试开发者 | session/flows/编辑/Mock/replay 薄门面；不依赖 Device SDK、手机连接、Wright 或模型 |
| `@vilox/wright` | 编写可维护测试代码的人 | test、fixtures/hooks、Flow、expect 和 Test 服务门面；复用前两者及统一合同，在有界 Node attempt 中执行 |

单仓私有生成客户端提供 transport、DTO、错误、事件、deadline 和协议握手；三个公共包复用同一源码与生成过程，不各自实现。私有 workspace 组件在发行构建时打入所需 SDK，不让公共 npm 包依赖一个无法下载的 `private:true` 包，也不另公开 `@vilox/client`/`@vilox/rpc` 产品。Wright 对 Device 和 Network 两个薄 SDK 都是明确的必需依赖，复用领域 API，不再打包第二份领域实现；安装 Wright 会带上两者，但不会因此启动网络。只用设备的人安装 Device SDK，不必安装 Wright 或 Network SDK。跨包错误用合同的 code/details 判别，不依赖多份打包后错误类的 `instanceof` 身份。包内不装整套 Mac App，不在每次方法调用时启动 CLI 或 daemon。

SDK 是 RPC 客户端，**仍需要 Go runtime**；安装包分离并不等于没有运行时。用户只装 Device 或 Network 的 SDK 和基础 runtime 就能写自己的程序，不能宣传成纯 JS、进程内直接嵌入 Go。非 Node 程序可按公开合同接入本机 API；本版不再增加未经需求的公共 Go SDK/Go 嵌入 ABI。

`@vilox/*` 是给写程序的人使用的 npm 命名空间，不是面向普通用户的几个 App，也不表示几个后台进程。Go CLI/MCP 和 Studio 不需要通过 Wright 调用底座。Go 负责事实与执行；TypeScript 用在 React 界面、第三方 Node SDK、测试作者代码和 Node worker。Rust 只承担 Tauri 本机桥，三端执行器使用各自平台语言。

### 2.3 运行与安装方式

| 使用方式 | 安装内容 | 实际进程与归属 |
|---|---|---|
| 完整 Studio / Codex | Mac App 或 CLI/MCP 插件及匹配 runtime | 默认一个共享 `viloxd`；Node 只随活跃 attempt 启动；入口退出不杀共享运行时 |
| 第三方设备程序 | Device SDK + 基础 runtime + 所用平台工具/执行器 | 可 attach 已选实例，或显式启动自有 Device-only child；后者不构造 Test、模型、Netplane |
| 第三方网络程序 | Network SDK + 基础 runtime | 可 attach 或启动 Network-only child；不构造 Device、原生执行器、Test、模型或 Node worker |
| 只用 CLI/MCP 操作底座 | Go `vilox` + `viloxd` 及声明的域 | 无需 npm SDK/Wright；按需启动或连接精确实例 |

只发行同源 `vilox`、`viloxd` 两个 Go 可执行。通过显式运行域 `device/network/all` 选择组合根，运行时仅构造已选领域；“基础 runtime”是安装清单子集，不是另写一套引擎，也不必为每个域编译新 executable。SDK 不在 npm 安装脚本中暗下二进制或启动服务，基础 runtime 从官方安装通道显式安装，缺失直接报 `RUNTIME_NOT_INSTALLED`。

完整 Studio 的默认发现位置是每用户一个共享实例；独立程序可有明确的自有 stateRoot/child，不能悄悄复用调用方未选择的实例。每个 stateRoot 单进程、单 SQLite writer，状态库有持久 storeId，不能仅以 socket/PID 判断同一事实源。领域子集实例不动态升级为完整实例；所需域缺失明确失败，不能切到另一个实例继续同一操作。自有 child 的 `close()` 只关闭它自己，先 drain 并保存未结算及关闭结果；不能完成清理时返回 needs_attention，不把退出说成资源已关闭。父程序崩溃不证明设备操作完成，持久 owner 引用继续阻止其他实例越过未知状态。attach 的 `close()` 仅释放客户端资源。

跨实例控制同一物理设备必须互斥：稳定平台/硬件身份的 OS 锁覆盖所有遵守协议的 Vilox 实例，不能只锁 stateRoot。锁只能协调 Vilox，不能承诺阻止人手、外部 ADB 或其他工具。锁释放也不证明旧输入终止；跨状态根的未结算 owner 发现与恢复见下文，缺证据时拒绝换源输入。

完整发行包的 Mac、CLI、MCP 共用 runtime manifest：Go 二进制、可选 Node/worker、同一份 React 构建、三端匹配的执行器与 Demo。浏览器资源与 Mac 内嵌前端来自同一构建，不在 Mac 打包时再造第二份。设备基础安装不需要 Studio、React、Node 或模型；网络基础安装不需要 Android SDK、Xcode、HDC 或手机 App。

### 2.4 第三方与平台依赖

当前 Go 直接依赖见 [go.mod](../engine/go.mod)：go-ios 适配 iOS 通道、x/net 提供 H2、gorilla/websocket、protobuf/protocompile、压缩与 JSON patch/schema、plist/yaml、modernc SQLite 等。它们是库依赖，不等于独立后台服务；基础运行域只构造需要的组件。

设备操作仍需该平台实际工具与信任：Android platform-tools/ADB，Harmony HDC/UiTest，iOS Xcode/xcrun、匹配 Runner 和必要开发签名。Network-only 不要求这些工具。当前 Wright 要求 Node ≥24，依赖 acorn、ajv、esbuild、looks-same、odiff-bin、yaml；其中 esbuild/odiff-bin 有平台二进制，不能把“基础 SDK 不在安装脚本拉起 runtime”误写成整个测试工具链纯 JS 或从不下载二进制。Mac App 使用 Tauri、React；网页不要求另装 Mac 客户端。

### 2.5 单仓代码组织与依赖检查

目录按职责收敛，不为架构图把可用的底层代码整套重写/改名；现有路径映射如下，提取后必须通过导入方向和独立组合检查。

| 路径 | 最终归属与调整 |
|---|---|
| `contracts/` | 唯一操作/类型/错误/暴露描述源和生成器；不放业务流程 |
| `engine/cmd/vilox*`、`engine/internal/api`、`webui` | 薄入口、Dispatcher、组合根与实例生命周期；workspace/policy 基础服务从 orchestrator 提取，不反向依赖 Test |
| `engine/internal/authority`、`providers`、`webview`、`screentext` | Device；平台执行、原生定位/等待和派生观察，保留现有有效实现 |
| `engine/internal/netplane`（含现有协议处理子模块） | Network；路由适配由组合根注入，数据面不导入模型/作者层 |
| `engine/internal/orchestrator`、`model`、`workersup` | Test；调度、AI、检查与作者 worker 生命周期，不复制 Device/Network owner |
| `engine/internal/store`、`evidence`、`authz`、`privacy` | 共享基础设施；显式接口，不发展成任意依赖的 common 工具堆 |
| 目标 `packages/device`、`packages/network`、`packages/wright` | 三个公共包；同一私有生成客户端源码供构建复用；当前 `worker/` 中公共作者 API 按此提取 |
| `worker/`、`desktop/`、`device/`、`fixtures/` | 私有作者进程载体、共用 UI/壳、平台执行器、原 Demo/项目测试资产；不再公开第二套作者实现 |

作者包与私有 worker 对同一冻结执行合同和 runtime manifest 构建，不保留新旧两份 index.ts/runner。目录调整必须保留源码/定义/产物身份验证；不让改包路径暗中改变冻结用例内容。

## 3. 运行时生命周期与跨入口可见性

### 3.1 启动、连接、停止

完整产品按需启动受管 `viloxd`，不要求登录时启动。Mac、CLI、MCP 的启动代码共用同一发现与握手规则：精确状态根、运行时实例、协议/schema/source 身份；并发首次启动用 spawn 锁串行化。地址已占用、版本不匹配或明确指定实例不存在时直接报错，不静默选另一套状态，也不连接旧版本。

读操作不凭 cwd 猜工作区。CLI 显式传工作区或选定配置；MCP 先 `workspace_list`/`workspace_select`，连接内选定项目。网络独立使用只需要显式存储/配置上下文，不需伪造被测 App、设备或 TestPlan。基础运行域也有轻量 workspace：Device/Network 管理会话、资产与保留周期，通用证据/GC 服务由运行时启动并遵守读取 reservation，不借用 Test 才能落盘。

`run.start` 等提交成功即产生持久 runId，由运行时拥有；CLI/MCP 退出、网页关闭或 Mac 窗口关闭只结束该客户端。设备会话、抓包和预览分别显式关闭；客户端拥有的临时会话可有断连清理策略，不能终止其他入口的资源。任何入口能通过同一运行时、工作区和 runId 查看该次执行、证据和报告。独立自有 stateRoot 的历史不会自动合并到默认 Studio；需要共享可见性时显式 attach 同一实例，界面显示正在连接的实例/根目录，不能按同名项目拼接两份历史。

空闲指没有在途操作、准备/恢复、设备控制会话、网络生产者、活动 run/worker、预览或待关闭资源。普通 SSE/MCP 连接、历史报告和打开的空页面本身不保活。默认全空闲五分钟后退出，这是产品初值，不是性能结论。退出先原子停止新准入并复核占用；新操作与退出竞争时客户端按明确的实例关闭结果重新连接，不能重发结果未知的变更。浏览器页面可提示运行时已停止，由显式连接动作恢复，不靠无穷探测保活。

普通 `engine stop` 忙时说明阻塞资源并拒绝；关闭运行通过 run cancel/stop 与原有结算链，不能以 kill 冒充清理。崩溃恢复先读取持久意图和原生/网络事实；未知结果保留，不能靠新进程启动自动变绿。

### 3.2 Mac 与本机网页

- Mac：React → Tauri Rust bridge → 本机 UDS API。
- 网页：同份 React → loopback HTTP/SSE → **同一 Dispatcher 与授权链**。同进程不再经 UDS 自连，不使用 desktop 全权 token 代替 browser principal。
- CLI/MCP：Go 薄入口 → UDS；MCP stdio 结束只停止该 MCP 桥。
- Node SDK：私有生成客户端 → UDS；不每个动作 shell 启动 CLI。

网页由运行时直接托管，CLI 也能显式开启网页入口，不要求先启动 Mac。监听地址、端口和精确 Origin 由该实例配置并返回，不写死 5123、不向外网默认暴露。Engine 管理 token 不下发前端；页面只持有本机同源会话与必要的防伪标识，服务端保留 workspace 范围的 browser principal。缺失或不符的 Origin 拒绝，状态变更请求使用同源校验与防伪机制。按已授权的工作区能力查看抓包原文，不为每次查看/编辑新增人工审批；策略管理权限另行限制。嵌入与独立浏览器下载均需实际落盘验收。

## 4. 统一操作合同与独立设备能力

公开领域操作、参数、返回值、错误、只读/变更、所需 scope、平台能力、CLI/MCP/SDK 暴露范围都来自唯一合同。公开操作名保持领域结构，例如目标 `device.app.launch` 在 CLI 为 `vilox device app launch`、MCP 为 `device_app_launch`、SDK 为 `device.app.launch()`；这是同一操作的语法投影，不是三份实现。上述新命名是目标合同，当前 schema 尚未全部具备；改名不保留旧 alias。

内部 attempt token、输入日志操作和恢复证明不全量暴露给 MCP。MCP 默认只得到模型可用的脱敏视图，不委托 `evidence.raw`；确有需要时由工作区策略显式授予，不做逐次审批。MCP 得到已授权的基础设备/网络操作，与完整智能测试提交并存；不能只暴露 verification.submit，也不能无条件转发所有 Engine 方法。缺 scope、平台不支持、准备未完成和结果未知分别返回明确错误。

设备基础能力包括发现/筛选、连接与准备、能力查询、App 列表/安装/卸载/启动/关闭、截图与完整性声明的树、稳定定位、点击/双击/长按/拖动/滑动/捏合、文本替换/追加、物理按键、方向、停止/诊断/恢复。预览/视频、快照 diff、App URL/deep link 等扩展同样通过能力查询暴露，不能把 diff 当原生动作。截图/树的 node 引用只在对应观察与连接世代内有效，类似 `@e12` 的简短编号也不是跨画面的永久定位符。每项按平台、真机/模拟器、系统版本公开 supported/unsupported/unknown，不能列出同名命令便承诺六种环境等价可用。

普通基础操作产生 operationId、输入结算和可查询证据，不自动生成“测试通过”。第三方可以直接组织自己的程序/断言，也可选择把结果提交给 Test；要宣称 Vilox 测试通过仍须满足完整检查与报告合同。

### 定位、等待、输入的唯一实现

原生 Selector AST 和 RE2 匹配由 Go Device 唯一解释。SDK Locator 只是可序列化查询与方法门面。原生 actionability、稳定性、等待预算和自动滚动策略也统一在 Go Device，不在 Wright、CLI、MCP 各写一份。DOM/WebView 有独立文档/frame 身份和真实调试协议，不能拿原生树代替 DOM。

每次操作固定请求身份和 payload；准入前的只读重采使用同一个截止时间，取调用 deadline、会话/attempt 上限的最小值，取消不重置预算、不隐式续权。已知永久错误即时返回；仅暂态条件未满足才在有界节奏下等待，能接收平台事件时用事件唤醒，不能用忙循环刷完整屏幕。

输入前仍需当前观察、唯一目标、来源与状态校验。自动滚动是独立持久化输入，有自己的回执；目标重新观察后才准入点击/输入。拖动两端必须来自同一有效观察；不能把已过期节点或旧图片当当前目标。响应丢失查询原 operation/input 身份；同原 store、owner、同请求体且合同明确为重复查询的 inputId 可重新提交查询，但不能跨新 store 派发。新实例身份不等于新 store 身份，旧观察在实例重启后也不能取得新输入资格。unknown 停止后续输入，绝不重新推理、换 inputId 或盲发下一次。取消只阻止后续派发：有真实终态仍按原回执结算，没有终态才能记未知，取消本身不能覆盖原结果。持久 planned/not_sent 与返回未准入都不算成功：准入前拒绝单独保存状态/原因，不污染已经派发的 input 结算；写入 planned 后取消必须明确终态化为未派发，重复请求不能把遗留 planned 解释成成功。已发生的自动滚动仍单独保留，不能把复合操作整体说成“未执行”。ACK、进程退出、截图以及人工说“成功”均不是原生成功回执。同 store 的幂等去重不是对原生/外部操作的 exactly-once 承诺。

## 5. 网络调试作为独立领域

### 5.1 会话、端点、路由与规则分开

`NetworkSession` 是首要对象，拥有明确监听地址、连接、流量、配置版本和关闭记录。`deviceId` 是可选的来源/路由关联，不能再作为 listener 的唯一索引。抓包入口可以服务模拟器、真机、电脑程序或普通 HTTP 客户端。只看流量时 capture + passthrough，不创建 Mock，也不需连接设备控制服务。

设备通过代理设置、App 注入或 ADB/HDC 反向路由接入某个端点；同一系统代理/路由槽在某时刻只有一个 owner。多个会话允许存在，但冲突路由必须明确选择，不能通过“两个会话”暗中改同一台手机的系统代理。路由与源 IP 只能证明路径，不能据此断言目标 App 精确来源。

`MockSet revision` 只含不可变匹配/响应规则和资产。可应用到多台手机/多个 session。`Binding` 将规则版本绑定到某个会话/attempt 的流量入口。命中、计数、响应顺序是独立运行状态，不写回规则。默认每个 binding 隔离；显式共享时固定 workspace、stateId 与规则 revision，原子分配响应与序号，持久化决定后再发送；重启不能悄悄归零。分配决定不保证客户端一定收到；发送中断保存未确认交付，不能回滚计数后把同一顺序响应再次分配为未发生，也不承诺外部交付 exactly-once。只对有状态 Mock 规则做原子序号分配；普通透传不新增逐请求同步规则状态事务。共享状态的请求间顺序是实际准入顺序，不保证网络到达前的业务顺序，重置必须显式生成新状态世代。

手工会话长期存在；测试只创建/借用经明确选择的资源，用独立 binding，结束后只关闭自己的生产者。借用手工路由需明确借用、CAS 保存/恢复原配置；默认发生冲突即拒绝，不自动暂停、污染或关闭手工会话。自动化完成不等于关闭所有端口。

### 5.2 高性能数据面与可编辑语义

保留 Go 网络数据面，不另建 Python mitmproxy 常驻服务，不把流量传给 Node/AI 再转发。这个决定来自现有实现与部署边界，**不是 Go/goproxy 已被证明更快**。现有 Netplane/协议实现继续评估和优化；第三方库按具体协议缺口吸收，不因为名字换栈。

转发与落盘各自有界：连接复用、流式读取、写入背压、请求/响应体分块或磁盘 spool；有限内存队列和显式配额，不按流量无限堆 goroutine/Buffer。小流量完整即时查看，大流量可分页/分块读取。要求完整捕获时，达到配额必须明确失败/partial、提示保留范围，不能丢字节却显示“完整”。

全文编辑与低延迟流式转发是不同模式：整包结构化修改要有缓冲上限；直播流/无限流按帧/消息处理，不能承诺先看完再转发。编辑记录保存原始数据、实际生效数据、规则/人工版本和响应证据。请求重放是新的网络副作用，默认不自动重放可能改变后端状态的请求。

| 协议 | 目标能力与真实边界 |
|---|---|
| HTTP/1、明文 H2 | 请求/响应、headers/body、编辑/Mock/重放；明文不需要解密 CA |
| HTTPS、TLS 上的 H2 | CONNECT/TLS MITM，客户端信任该会话 CA 后查看明文；pinning、未走代理的 QUIC 不承诺透明解密 |
| 原生 gRPC | H2、原始帧、messages、trailers、terminal status；有 descriptor 才做可靠类型解码/结构化编辑 |
| gRPC streaming | 保留双向消息顺序、背压、取消和终端来源；**当前结构化 patch 只实现 unary，流式结构化编辑是实施差距** |
| gRPC-Web | 作为独立协议识别/处理目标；当前只能按 HTTP 原始字节查看，不能套用原生 gRPC trailers 语义 |
| WebSocket | 双向帧、时间与关闭原因，显式帧编辑/注入按会话准入；不伪装成普通一次 HTTP 响应 |

数百用例只在活跃并发需要时创建网络入口。未启动用例不占端口；结束即回收所属入口和连接。旧连接钉在旧 binding，不能通过复用地址把迟到请求算到新用例。相同 Mock revision 跨设备共享不意味着可变命中状态全局共享。

## 6. 智能测试与 Wright

Wright 是**可选的代码编写与测试执行层**，有明确用途：test、fixtures、hooks、数据参数、Flow、expect、Locator 门面，以及调用规划/探索/报告服务。它不拥有设备、网络、业务真值或最终报告。它复用 Device/Network API，不再复制原生等待或代理生命周期。

Test/AI 在 Go Test 模块：模型只提出结构化计划、目标、动作 intent 和解释；所有副作用仍由领域服务准入。没有模型配置时确定性测试、手工设备、抓包、Mock 均能使用；需要模型的操作明确不可用，不模拟“智能成功”。

主要流程不是只能“先生成 Mock”：

1. **基础调试**：选择设备/网络入口 → 观察/操作/抓包 → 可选编辑与 Mock → 查看原文和结果。
2. **需求验证**：需求 + 当前代码/知识 + 预期 → 草稿（路径/输入/Mock/检查）→ 有界试跑 → 分别验证 UI、请求、响应与真实后端效果 → 保存可复核结果。
3. **给定 Mock 和路径**：读取给定规则/参数 → 实际操作与观察 → 形成可维护 Flow/TypeScript 与断言 → 保留来源 → 评审后成为不可变回归版本。
4. **探索**：有预算的观察与动作、路径覆盖和候选缺陷 → 可追溯草稿；探索覆盖不等于业务正确，不能自动报“通过”。
5. **回归**：冻结定义 × 数据行 × 显式设备/平台矩阵 → 按设备 lane 调度 → 每个 attempt 独立上下文和结算 → 聚合报告。

控件树/DOM 提供结构化定位；视觉模型处理无法结构化表达的画面与意图；OCR 是独立文字读取能力，不能替代业务 oracle，也不是所有操作的前置条件。当前 macOS Apple Vision 是已有后端，不是横评胜出或全部平台通用方案；是否增换实现以实际中文/多语种准确率、延迟、成本和发行条件判断，见[感知比较](research/SCREEN-PERCEPTION-COMPARISON.md)。

### 知识来源与 OOPS

Vilox 通过已选 workspace 的配置和约定识别知识：显式 `sourceRefs`/`knowledgeRoots`，未指定时才读取 workspace 内 `.knowledge`。默认目录不存在表示无该知识源，不向全盘、cwd 或别的项目猜读。OOPS 可维护这个目录或提供声明的项目内文件，两个产品不合并、不互为必装依赖。额外外部数据源必须显式配置边界后另行支持，不能现阶段写成已可任意读取外部目录。

每次规划/迭代读取有界文档集合并固定路径、内容哈希、文本与 bundle digest；同一次多轮模型调用使用该快照，避免混入两版代码。后续新需求重新读取并保留旧上下文出处。规划结束发现来源已变化时仍保存候选与原快照，标记 stale/review_required 并展示差异，不自动混版，也不因代码仍在编辑无限重试。冻结或执行明确记录采用哪个快照及其审阅状态，文件更新不把旧文本升级成当前事实。对操作和断言的正确性还需真实观察与网络/后端证据。

### 用例、数据、迭代与失败复测

CaseDraft 有 revision，编辑/试跑/冻结/导出指定 expectedRevision 并 CAS；模型不能覆盖用户新编辑。CaseVersion/Definition 保存完整作者源码、输入、Mock、descriptor、知识与 runtime 身份，旧运行与报告不因续写改变。接受的版本作为之后迭代基线，试跑和手工保存不自动提升基线。

新增需求可以新增 case，也可明确续写 baseCase/revision；保留旧义务，展示预期、输入、Mock 与断言的差异，不能因为同名 check 就声称旧场景还在。原 TypeScript 项目保持源码迭代，不强行转 Flow。历史 gradation_air 的定义/断言/数据按场景族、平台变体和 oracle 迁移；不把函数数当真实业务场景数，也不要求先逐条运行所有旧用例才能开始迁移。

失败复测产生新 RunPlan，固定所选失败 case、数据行、设备、原定义与修复版本的映射；不改原报告，不因筛选少跑就宣称全量通过。先停止有问题的平台后续输入，修复后跑失败集合，再跑完整集合。unknown 原输入先只读核查/独立恢复，不把“重跑 case”当作重放许可。

调度数量取设备控制 lane、配置并发和资源预算最小值。排队几百/上千用例只增加持久任务记录。Node worker 只随活跃 attempt 数量增长；初版每活跃 attempt 独立进程，结束 drain/终止，不能未经测量就池化带全局变量和定时器的任意作者代码。网络和模型并发另有限额，不等同于用例总数。

## 7. 事实、证据、结论与安全边界

### 多实例仍只有一个设备 owner

状态根锁只保护该实例的数据库，物理设备锁才保护受管设备。设备/路由锁和引用统一位于每用户固定共享目录 `~/Library/Application Support/Vilox/ownership/`，独立于任何 stateRoot；所有遵守协议的实例（含基础域 child）按同一稳定身份/路由槽规则发现它，不能另选私有位置。其他宿主须定义等价的每用户固定位置后才可支持。每台硬件另保留一个权限受限、持久化的 owner 引用：格式版本、protocolVersion、设备身份、原运行时/状态库身份与路径、控制连接来源。它只指向原事实源，不复制 input journal、业务数据或密钥，不形成另一个常驻服务。

取得硬件锁后，在启动控制生产者或派发任何输入之前先读取既有引用并核对版本，再可靠发布本次引用；读取、版本解析或发布失败均不准入。读不懂/版本不符按未结算处理，引导使用原匹配版本恢复；不按空文件处理，也不添加旧协议兼容运行路径。旧引用未确认关闭时，新实例必须检查原库与原生 journal/执行源事实，不能用新建 stateRoot、PID 消失、锁空闲或修改引用绕过隔离。原库丢失/不可读、连接身份不匹配或旧生产者未确认关闭均停止输入并报告需恢复；不得删除引用后从头控制。只在原 owner 的输入/资源已真实结算或具有独立恢复证明后清理/替换引用。

引用在副作用前发布，原数据库保存意图与终态；不尝试让两个文件承诺跨文件原子事务，也不把引用当终态证据。崩溃可留下需核查的旧引用，不能留下无出处的已派发输入。实现须覆盖发布前后、数据库提交前后、派发前后与关闭后的崩溃窗口。新状态库不得清除旧引用，只能回到原 store 按原身份恢复。原库丢失或搬走时先恢复原 store/密钥；无法恢复则当前产品保持 blocked，不能凭手工“放弃记录”接管。这项限制不能包装成全自动恢复：当前 `runtime_recovery.go` 及平台适配依赖原库保存的 owner、输入与恢复计划，已有 iOS/Harmony 模拟器恢复源码也不能处理原库缺失；真机/各平台独立恢复能力仍按实际 capability 和收据判断。将来若支持无原库恢复，必须另有沿原 owner 身份验证的可信日志或关闭旧执行源证明，本版不承诺。

硬件锁键不使用会变化的 USB/Wi-Fi 地址，也不使用可复用的 emulator 端口；必须绑定稳定硬件/模拟器实例身份，boot 是独立运行世代，不能通过重启换锁键绕过旧义务。系统代理和 reverse 等路由槽另有同样跨实例的 owner 引用，不与原生输入锁混用。Network-only 不自动装平台工具；手工设代理不需要控制设备，自动设备路由附着才要求对应显式适配能力。每个网络实例/工作区的 CA 指纹随端点公开，切换后必须重新核对客户端信任，不能把未知 TLS 失败直接认作 CA 问题或伪造已信任。

### 证据与权限

Device 的操作回执、Network 的流量/Mock 证据与 Test 的检查结论分开。基础操作成功不代表业务通过；UI 显示成功不证明后端真实改变；Mock 响应成功不证明服务端持久化；模型解释不能覆写检查结果。

原始证据和普通日志/AI 内容分离：完整流量保留并允许查看，Token/Cookie/密码等对日志和模型进行基础脱敏；不能改真实请求、用户输入或内部控制 hash。脱敏规则变化不能延长旧观察的输入资格。不扩展企业隐私治理、审批平台或一次性配对票据。

原生控制复用平台授权调试通道：Android ADB、Harmony HDC、iOS 官方配对/Runner 通道。不重新引入自建设备 mTLS 或接入 Keychain 凭据。平台开发签名、系统调试信任、HTTPS 解密 CA、本机 API 权限、模型服务凭据与本地证据加密各有不同用途；不得统称“临时设备证书”，也不能为消除弹窗而删除证据密钥。

KeyStore 的选择是运行时组合参数，所有模式对同一 stateRoot 使用同一已确定后端和密钥引用，client/secret/证据密钥按 storeId 与用途分命名空间，不跨状态库复用同名 `client/cli` 身份。macOS 默认复用稳定 Apple 签名和系统 Keychain；无头读取必须非交互且有界，授权不可用即返回明确错误，不挂住自动化等待系统弹窗。其他宿主/CI 需要显式可用的安全后端，当前尚未具备的不得宣称已支持；不自动退回明文、内存密钥或重新生成密钥。现有 macOS Keychain 适配使用 cgo/Security.framework，不能因 SQLite 是纯 Go 就声称整个 runtime 无 cgo。

证据先可靠保存再发布引用与结论；SQLite WAL、原子元数据/事件和输入 intent 语义保留。已有 CommitEvidenceGroups 批量提交不能被当作尚未做过的优化。报告区分生命周期、检查结果、输入确定性、证据完整性和清理；缺失检查、尚未运行、unsupported、unknown 与失败分别展示，不能压成“没报错就是通过”。

## 8. 产品界面与场景推演

工作台围绕工作区，设备、网络、用例、运行/报告、模型/设置提供同一套可交叉跳转的资产。智能测试可直接引用已有网络会话/Mock，网络页也可以从流量创建规则或用例；不强迫每次调试进入 AI 向导。设备页直接做基础操作，测试页显示计划、当前动作、阻塞原因与停止状态。

| 场景 | 应有行为 |
|---|---|
| 手机 A 自动化，B 人工 Mock，C 只抓包 | A 独立设备 hold/attempt/binding，B 手工 network session，C passthrough；彼此不覆盖配置 |
| 不连接设备，只调试 API | 只开 Network；无设备/模型/测试准备 |
| 一份 Mock 用到两台设备 | 共享不可变 revision；各自命中状态，显式选择时才共享状态对象 |
| 同台设备手工操作与自动化同时争用 | 明确 busy/排队；不能同时执行原生输入 |
| 同设备两个网络会话 | 会话可共存，具体 App/系统路由槽只能有明确 owner；不声称所有流量自动分流 |
| Codex 发起执行后打开 Mac/网页 | 打开同 runtime/workspace/runId，订阅当前状态与持久历史 |
| MCP 退出、Mac 关闭 | 已提交任务/其他入口继续；仅释放该连接自己的资源 |
| 测试中关闭网络/设备断线/Engine 崩溃 | 停止对应后续操作，保存部分证据、未知与未清理资源，按原 owner 恢复 |
| 几百用例、三台设备 | 三台可用设备对应有界活跃 lane/worker；无网络用例不创建代理入口 |
| 网络流量很大 | 数据面背压/分块，UI 分页；达到预算明确 partial/失败，不静默丢包 |
| 无模型或无 .knowledge | 确定性操作和测试可用；依赖模型的步骤明确不可用，缺上下文不猜业务预期 |
| iOS/Harmony 某平台能力不足 | 显式 unsupported/unknown，保留其他平台独立结果；不靠备用坐标假成功 |

## 9. 性能机制与验收方法

高性能是可测的交付条件，不由 Go、守护进程或少几个进程自动保证。先定位开销，再更改实现：原生采集、树/截图体积、解码/遮罩/编码、RPC、SQLite/Keychain、Node 冷启动、代理协议、UI 刷新分别计时，不能从 Activity Monitor 的一个峰值直接归因。

| 负载 | 必须采集 | 机制与验收依据 |
|---|---|---|
| 真空闲、开空页面、MCP 仅连接 | CPU 时间/唤醒、RSS、存活进程、代理端口 | 不刷完整观察/历史；按空闲规则退出，无遗留 producer |
| 单端与三端定位/输入 | 端到端 p50/p95/p99、observe 次数、原生/处理/落盘分段、成功率 | 统一等待、事件唤醒、有界只读重采；同源正确性检查不能减弱 |
| 300/1000 case、固定三 lane | 峰值 worker/process/listener、RSS、FD、WAL、总体耗时 | 并发上限固定，进程/端口不随历史用例数增长，重复批次无资源累积 |
| HTTP/TLS/H2/gRPC/WS、小包/大包/长流 | 吞吐、延迟分位、CPU/字节、内存、完整性、取消与背压 | 与 passthrough/不开捕获/开完整捕获分组对比，不混为同一负载 |
| UI 同时看执行与网络 | RPC/事件数、刷新耗时、首屏和列表滚动、导出落盘 | 分页与增量事件，统一刷新协调，不因多窗口重复全量抓屏 |

可先设空闲 CPU p95 ≤1% 单核、三 lane 1000 case 的活跃 worker ≤3 等预算；这些是**待测目标**，不是已有成绩。延迟/吞吐绝对 SLO 需在固定机器、系统、产物、屏幕/协议负载下建立当前与重构前或上游基线，之后锁定；没有同环境对照不能声称“快几倍”。CPU >100% 在 macOS 表示使用超过一个逻辑核，不自动等于异常，也不能解释掉持续无效工作。

已有历史候选 r27 包含 66 项适用 Demo/Hybrid/业务执行与 CPU/耗时采样，见[源码复核](research/CURRENT-SOURCE-REASSESSMENT-20261021.md)。它是该候选的证据，不是当前根树完整验收，也没有提供当前/旧版/上游的同环境性能优劣结论。本轮不运行设备或模型、不更新实现状态。

## 10. 当前实现到目标的完整差距

以下是本轮源码复核得到的差距，不能写成已经实现。检查点和产物是一份完整交付清单，不表示按批次交付半成品。

| 当前源码 | 最终调整 | 完成证据 |
|---|---|---|
| `viloxd/main.go` 无条件装配全部领域，用户全局 Singleton | 显式组合、领域依赖倒置、惰性资源和明确实例边界 | 无 Node/模型/代理基础安装启动检查；跨实例同设备互斥 |
| Wright 是唯一 npm 作者包且 API 多需 attempt | 拆出两个领域薄 SDK、复用私有生成客户端；Wright 为可选作者层 | 独立普通 Node 示例、发行安装/依赖/类型检查，禁止缺配置假成功 |
| Locator/actionability 分布在 TS，Engine 有另一个 wait | Go Device 唯一 actionability/等待服务，统一 attempt/manual 上下文 | 六环境能力矩阵、取消/断线/未知/多目标/滚动检查 |
| `network.open` 必填 deviceId、listeners 按 deviceId，当前无条件 EnsureCA | session/endpoint 为主，可选路由和来源；只有明确 TLS 解密需求才创建/使用 CA | 无设备捕获、多端点、路由冲突、三设备并行 |
| Mock rules 无共享计数/顺序状态 | 不可变规则 + 独立 binding/shared 状态、持久化序号 | 并发共享/隔离、重启无静默归零 |
| MCP permits/delegation 未完整开放基础能力 | schema 暴露描述与 domain scopes 驱动 CLI/MCP/SDK | 同一操作跨入口错误/参数/结果一致；授权边界检查 |
| CLI/MCP 只连接已有 Engine，无 idle 退出 | 单实例发现、串行启动、精确握手、无活跃资源后退出 | 并发启动、忙时 stop、MCP EOF、跨窗口继续运行 |
| Web 同进程自连 UDS/desktop token，地址与 Mac 启动耦合 | 同 Dispatcher 的 browser principal，CLI 也能开网页 | Origin/权限、同 run 可见、断线恢复、Mac/Web 导出 |
| raw 规则视图与 full 导出依赖 desktop/cli human kind | 原文查看按 scope；受验证的 browser 会话可做范围选择/完整导出，MCP 默认脱敏 | browser 规则可见、scope 拒绝、完整 ZIP 落盘；rawExportPlan 只选导出范围，不新增审批 |
| 跨库设备/路由 unresolved owner 没有共同发现合同；恢复依赖原库 | 固定共享 owner 引用及版本校验，原库丢失无法恢复时明确 blocked | 多 stateRoot/USB-Wi-Fi/模拟器身份、崩溃窗口与缺失原库检查 |
| frozen run.testIds 可筛选，但无完整失败复测产品合同 | 新 RunPlan 选择与原计划/版本映射，清晰 partial/full | 失败子集后全量、定义更新、unknown 不重放 |
| SDK-only 仍依赖全量装配、KeyStore/GC 没有独立组合合同 | 显式 workspace、证据保留、非交互 KeyStore，基础安装不加载 Test | 无 Test 的落盘/读取/GC 与密钥不可用即时失败 |
| 平台实现、Demo、模型/UI/发行有分别状态和历史证据 | 保留原 Demo，重建同源完整收据 | 构建、模拟器、真机、模型、发行分别通过，不能互相替代 |

删除错误的“Wright 唯一智能层”和 JS 原生等待 owner，保持 Go Selector 唯一；移除 device 强绑定网络、硬编码 MCP 白名单、同进程 web 自转发、无 owner 的后台服务与旧 alias。允许无状态 SDK `DeviceSession`/`NetworkSession` 门面；禁止的是第二套物理设备锁、输入日志、代理状态机和报告 writer，不能再用类名搜索替代职责审查。

不恢复旧 TS Service、旧数据库/CA/schema 迁移器、兼容请求、8899 接管或业务耦合。最终目录按职责收敛，而不是另起 next 项目；产品重编译并使用匹配的新协议。过渡实现不对外暴露为第二产品路径。

## 11. 依据、讨论与接受边界

本方案依据用户场景、当前调用链和固定上游源码，不把仓库目录数量当成模块成熟度。主要吸收：agent-device 的 typed client、资源归属和空闲回收；MobileNext 的基础设备层/CLI/MCP 与测试作者层分开；iCTRL 的窄执行服务；Appium/Maestro/uiautomator2 的平台驱动与测试编排分工；mitmproxy 的数据面与交互分离；DITING 的来源与复测证据关系。吸收点、反例、确切 SHA/文件和本轮 Pi 讨论见[架构审查记录](research/ARCHITECTURE-REVIEW-20261022.md)，持续项目总表见[调研入口](research/README.md)。

完成判据是：这份设计没有互相矛盾的 owner/生命周期/接口，所有用户场景有确定归属；之后实现还需完成上表与[实施矩阵](IMPLEMENTATION-MATRIX.md)的实际检查。本轮文档审查通过不意味着当前代码已经达到目标，不能自评分“9分/90分”替代实现和运行证据。
