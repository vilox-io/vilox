# `@vilox/profile-bilibili`

## 业务边界

Bilibili 是 Vilox 的可选第一方业务 Profile，不是 Wright 或 Network 核心的一部分。项目只有显式选择 `profileId: "bilibili"` 后，才会获得广告位、Fixture、Bilibili 协议扩展和广告业务判定。没有 `profileId` 的项目直接使用 Wright Core，并拒绝这些业务数据与检查。

TypeScript 实现位于 `packages/profile-bilibili/`，Go 协议实现位于 `network/providers/bilibili/`。Product 组合层在该可选包已安装时注册它；Wright 与 Network Core 不导入 Bilibili。

## Profile 提供的能力

- 广告位目录、数据合同和 Scenario recipe；
- 从完整抓包生成只读 Baseline；
- 读取并记录 Fixture 文件哈希与字段来源；
- 冻结本地 bapis descriptor snapshot；
- Bilibili metadata Header 解码；
- wise/mobile 事件 ACK、View Guard、Feed/Story 注入；
- View 与 Feed 广告身份到 wise 上传的关联；
- `bilibili.view_ad_exposure` 与 `bilibili.feed_ad_exposure` verdict。

普通 UI、前台、网络数量、字段和 Mock 命中检查继续使用 Wright 通用合同。

## Fixture 流程

1. 从本次完整抓包中选择成功响应作为 Baseline。
2. gRPC/PB Baseline 必须绑定 descriptor hash 与实测请求身份；JSON 保留无损数字。
3. 从项目配置的 Fixture root 读取素材并记录 SHA256。
4. Placement recipe 生成不可变 Scenario，显式绑定 case IDs。
5. Wright 校验 Project/Profile/Case/Scenario，Network 再按 `profileId` 校验业务协议扩展。
6. 运行时只激活选中的 Scenario。必需 Mock 未命中为 blocked；相关网络或 TLS 证据不完整为 inconclusive。完整已捕获请求可以证明数量下界，不能据此证明精确次数、零事件或全部字段。

当前 recipe 覆盖代码中已声明的播放页框下、暂停/结束页、评论、动态、搜索、热门、Story、天马、视频弹幕、直播 Tab、个人空间、PGC、开屏与 TopView 等广告位。具体合同以 `placement-contracts.ts` 和 `placement-recipes.ts` 为准。

## 协议与素材输入

安装 Vilox 不需要其他内部工具或旧测试工程。JSON 流量与通用 UI 测试无需 bapis。
PB 测试由项目明确指定 `.pb` descriptor 或 `.proto`/`vilox-proto-source` manifest。
`protocol.local-bapis` 是可选的开发导入：输入为 `{projectId, sourceRoot}`，其中
`sourceRoot` 必须指向一个干净的 bapis 源码仓库根目录。Vilox 导出指定 Git 提交、
拒绝链接到外部文件的源码，使用包内 Network/protocompile 编译器冻结全部传递依赖
和动态 Any 类型，再按 descriptor SHA-256 保存。无需外部 protoc 或 Python PB 模块。

Fixture 只读取项目显式配置的 `fixtureRoots`；这些目录可保存用户提供的 JSON 样本，
默认不寻找其他工具、其他工程或它们的安装目录。

## 业务判定

View 曝光使用 `aid + creativeId + requestId + sourceId + resourceId` 关联广告响应和后续 wise 上传。Feed 曝光使用本次注入 marker、rule ID 与广告身份关联。wise 请求必须在广告响应后出现、完整解码并获得成功业务应答。

以下事实都不能单独证明广告链通过：

- Mock 命中；
- 页面出现广告；
- 只捕获一个 wise 请求；
- 网络中没有看到失败事件；
- 模型认为流程已完成。

相关 host 出现 TLS 拦截失败、流量归档丢失、请求/响应不完整、身份不唯一或 descriptor 不匹配时，Profile 返回 inconclusive 或 blocked，不把缺失证据当作零事件。

## 三端业务验收

三端共享用例目标和预期，平台差异写入各自计划。Android 可使用已授权的系统代理；iOS/HarmonyOS 使用项目显式配置的 App 代理路由、被测 App 的代理与 CA 信任、实际 TCP peer 隔离和完整协议解码。具备这些前提时，三端都可验证 UI、Mock、PB/JSON 和展点；缺少实际流量、TLS 失败、身份不唯一或证据不完整时仍返回 unsupported、blocked 或 inconclusive。当前 iOS/鸿蒙 CMP Search 已分别捕获 Mock、广告和匹配计费 click，证据及各自完整性边界见 [交付审查](DELIVERY_REVIEW.md)。鸿蒙当前 App 注册的 Search 路由为 `bilibili://search?keyword=...&save_history=0`，业务计划保留原 URI，Device 只负责按已查询的入口派发。

每个平台先运行 `dev.vilox.demo` 验证 Device 合同，再运行对应 Bilibili Debug 包验证真实业务。报告必须记录设备 ID、系统版本、包身份、Scenario、EvidenceBundle 和清理状态。

## CMP Search / Comment 运行问题与修正

Mock 可以预先准备多套数据。每条规则可声明 `enabled: false`；未声明时保持启用。
同一接口允许保存多条禁用预置，启用的规则必须具有无歧义的请求匹配条件。
禁用只停止该规则的匹配，不改变显式声明的 `strictHosts`：普通代理按原策略转发，
严格 Fixture 场景仍拒绝未匹配的请求。Bilibili 的场景输入引用只绑定冻结场景里启用的规则。

运行中的 Network Worker 支持这些接口，均使用原有的私有管理认证：

- `POST /rules`：`{"rules":[{"ruleId":"preset_a","enabled":false},{"ruleId":"preset_b","enabled":true}],"client":"设备实际 TCP peer IP"}`。批次整体校验后一次生效，失败不改变原配置；省略 `client` 时修改默认规则。
- `POST /activate?client=设备实际 TCP peer IP`：给该设备激活场景，保留其他设备的配置和观察窗口。
- `GET /flows/history?client=设备实际 TCP peer IP`：读取保留的历史。历史不冒充当前断言窗口。

Product 的 `NetworkWorker` 对应提供 `setRulesEnabled`、`activateForClient`、`history`。
本轮没有增加新的 CLI/MCP 开关界面，也没有切换正在被其他任务使用的共享安装或 8899 服务。

规则切换不需要等待后台上传结束，也不重启监听器。已接收的请求绑定原规则、Profile
和 descriptor，新请求使用新配置。规则开关保留当前流量窗口；每条流量记录
`configurationRevision`。场景激活或设备 scope 变更会开始对应的新窗口，旧请求仍保留在历史中，
不改写它们的 `scenarioId`、`captureGeneration` 和 `scopeGeneration`。Schema 变更仍检查
启用的 gRPC 规则；在途请求继续持有原 descriptor。

JSON 替换响应只还原 Vilox 的精确数字标记，保留其余原始字段顺序、转义和数字写法。
CMP Search 的 Lottie 素材曾因代理重排 shape 字段而触发原生解析异常；保留原文是
代理合同的一部分，不能把这一现象直接算作业务代码缺陷。

TLS 失败表示 HTTP 解码前的加密握手失败。按 TCP peer 和规则 host 归属：
Search 记录里的 `mime.baidu.com:443` 证书拒绝不会阻断另一 host 的精确 Mock 检查；
目标 host 失败、无法归属的失败、相关请求未结束或流量归档丢失仍会影响验收。
“至少一次”必须有完整请求作为证据；精确次数、零事件与全部字段仍要求完整的相关窗口。

iOS 原生点击可以处理同一原生控件的动画位移，但要同时确认语义身份、祖先、状态与
前后观察中共同未遮挡的点击区域；派发前再次检查当前原生边界。像素动作仍要求新旧图像一致。
截图期间控件树变化时丢弃该图像、保留最新有效原生树和警告，不输出混合的树与像素。
原生完整值或可见性通道本身失败时仍拒绝观察，不添加旧协议兼容或绕过系统认证。

iOS Search 的无标签 TextView 在原生快照中 `label: null`，WDA 的 `wdLabel` 也返回 null。
将其归一化为空字符串后用 `label == ""` 查询，会在控件身份和边界稳定时错误地拒绝输入。
输入查询现在以已绑定的原生 UUID、类型和非空标识定位；仍核对原生边界、App、祖先、
密码状态及输入回读，原生实例替换或派发前移动仍拒绝，已确认的输入不自动重放。
播放器里无标签 `Other` 控件也有相同的 null 标签；原生点击查询同样按观察里确认的
UUID 绑定，不能换成同位置的其他实例。原有 App/祖先/共同独立点击区域与派发前边界
检查仍适用，动态视频截图的像素点击校验不放宽。保存的完整播放器快照用于离线回归，
这只验证定位与动作合同，实际显示控件和返回搜索页仍需部署后真机复验。

Search 后续的卡片 CTA 观察中，大卡片 Button 与 CTA Button 同属一个父节点，
并非原生父子关系。两者有重叠且快照没有绘制顺序或原生命中证据，几何策略仍阻止点击。
不能凭截图或矩形包含关系把兄弟节点改写为祖先，也不能直接放宽遮挡规则；
需要在设备空闲时补充对应原生实例的可点击/命中证据后，再判定是否属于误阻挡。

开启 `diagnostics.crashes` 后，UI 检查通过的 Case 也查询当前 Case 时间窗内的原生崩溃证据。
Android 同时读取 ApplicationExitInfo 与 crash-buffer；fatal 日志注明它不单独证明进程退出。
iOS 支持 JSON 与文本 CrashReporter 格式，并核对 App、PID 和时间。
确认的 crash / ANR / fatal 会把 Case 判为 failed，随后记录最终 `case_completed`，确保时间线与报告一致。
数据源不可读时记录诊断不可用，空历史不证明 App 没有崩溃；未知动作或未结算所有权仍禁止发起诊断。

以上实现经过本地 Worker/API、并发原生 HTTP、判定和 Driver 回归。实际设备复验必须在运行
安装切换到相同实现后进行，不能用本地 fixture 的通过代替 CMP Search / Comment 真机验收。
## Native-first search execution

Keep the existing a11y identities for normal Search flows. A reviewed field or
button can explicitly declare a visual description for a native unavailable or
missing target, for example:

```ts
await page.getByTestId('search_submit').tap({
  timeoutMs: 10000,
  visualFallback: {instruction: 'The Search submit button beside the search field', nativeTimeoutMs: 1500},
});
```

Use the actual App's verified identifier and description rather than this
illustrative ID. The fallback shares the ten-second step budget; it does not
extend it or repeat an acknowledged/unknown search submission. Fields still need
native editability, value and non-password identity before text input.

Activate the case's bound Mock window, fill and confirm the search phrase,
submit once, then wait for the explicitly declared response and result condition.
Avoid fixed sleeps when a reviewed readiness condition is available. Batch only
compatible bindings and consolidate reporting after execution. Read acceptance
coverage independently of capture/probe verdicts. UI-tree absence and exact
counts cannot be inferred from a screenshot. Cold startup, warmed preparation,
Mock activation, native collection, input, model and report-review costs belong
to separate comparison measurements.
