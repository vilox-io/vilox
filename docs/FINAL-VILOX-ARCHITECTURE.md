# Vilox 最终产品架构

这是最终目标架构和删除清单。它不承担旧版本兼容，不保留两套执行器，也不
把过渡 adapter 当成产品能力。当前实现必须按本文收敛，未达到的部分保持
未完成状态，不用包装层伪装成完成。

上游维护位置、最新固定源码、吸收决定与当前实施差距统一见[最新源码复核](research/CURRENT-SOURCE-REASSESSMENT-20261021.md)；旧研究目录或远程 HEAD 核对本身不表示机制已落地或运行通过。

## 产品入口

Vilox Studio 保留 Mac Tauri App，并提供共用 `desktop/` React 界面的本机浏览器入口。Tauri 经 Rust bridge 调用 Engine；生产浏览器入口由同一个 `viloxd` 在显式 loopback 地址托管构建资源，转发 RPC 和事件到同一条 Engine 权限链，不向页面提供 Engine token。它不是第二个设备宿主，也不表示 Mac App 已删除或界面已全量验收。

Mac 默认状态目录与 CLI 相同；也可通过显式 `--state` 选择绝对目录并在窗口标题显示。该根统一决定 UDS、Keychain 客户端身份和内置 Engine 启动参数；无效参数直接失败，不回退、不迁移。选择已有 Engine 的状态仅连接该 Engine，单用户单 Engine 的约束保持一致。

发行包从同一个已验证插件运行时取得 `runtime/web`：浏览器由 Engine 托管它，Mac 将同一目录嵌入 Tauri。Mac 打包不得另行编译第二份前端。ZIP 导出须在 Mac 的实际 WebView 下载链路与浏览器中分别确认；页面点击或构建通过不能替代文件落盘。

```text
Vilox Studio / CLI / MCP       @vilox/wright
            │              test · Locator · expect · Agent
            │              plan · explore · replay · report
            │                         │
            └───── Engine RPC ─────────┘
                          │
                          ▼
        Vilox Engine
  authority · scheduler · network · evidence · verdict
       │                  │
       ▼                  ▼
 Native Executors      Network Core
 Android/iOS/Harmony   HTTP/TLS/H2/gRPC/WS/Mock
```

当前最终产品不内置 Bilibili 业务包。若未来需要，必须作为独立 Profile 插件
单独实现和显式打包；普通 UI、搜索、抓包和 Mock 不依赖它。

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

- `defineConfig`、`test`、test 级 fixtures、Flow；beforeEach / afterEach 已有实现中的源码，最终生命周期验收见矩阵；
- Locator、auto-wait、expect；独立 DOM/WebView 通道使用实际调试协议和文档身份，不用原生树观察替代；视口外的 DOM 点击／输入先通过 Engine 的 `web.scroll` 单独准入并取得回执，再重新观察后准入激活操作；读取和断言不滚动，滚动未知或取消时不继续点击；
- 原生 Locator 只构造 canonical Selector AST，由 Engine 唯一匹配；支持属性、RE2、组合、后代和相对过滤。完整性或字段未知时返回不可判定，不当作空集合；原生执行器只消费当前捕获的 `nodeId`；
- Flow 使用相同 Selector AST。收集器把已解析的静态 Flow 选择器与原文哈希、实际资产路径一起交给 Engine，在冻结和发布定义前调用唯一 RE2 编译器；运行时构造的 Flow 仍在实际操作时校验，不宣称静态分析整个动态函数；
- Screen 文本识别是显式的截图文字通道，当前由 Engine 在 macOS 上对实际 masked 截图运行 Apple Vision，不是普通 Locator、视觉 Agent 或网络测试的前置条件。同帧条件共享一份图像；capture 身份、识别配置、行框和哈希进入证据。识别延迟不延长输入权限或改写捕获时间。该实现沿用重构前选择，尚未证明优于其他 OCR；来源与多项目比较见[界面感知复核](research/SCREEN-PERCEPTION-COMPARISON.md)；
- 结构化跨页采集使用显式 container、起止标记、稳定键和顺序重叠证明，数据结果带完整／部分覆盖状态，不保留过期 Locator，不重放未知手势；
- Agent 的 act/query/watch/check。`act` 会把模型动作重新送回同一条输入准入链，
  `query/watch` 只使用当前 masked observation，并由 Engine 按调用方 JSON Schema
  校验模型结果；未配置模型时明确返回不可用，不伪造结果；
- `Agent.locate` 返回不可变 `VisualTarget`：直接定位，或搜索区域后精确定位。裁图由证据层从实际已脱敏截图派生，记录来源、图像哈希、物理坐标变换和模型引用。`click/type` 重新捕获、结合历史参考图定位当前目标，最终动作仍只生成一个原生输入；点击检查目标像素区域，输入要求唯一且真实可编辑的节点；
- plan、explore、replay、report。草稿冻结由 Studio／交互式 CLI 明确发起，仍由 Engine 的 `case.freeze` 执行；作者 SDK 不拥有人工批准权限。批量执行由多个源码入口和数据行收集成一个冻结测试集，再由 `replay` 提交该测试集与设备矩阵，Engine 统一并发调度；没有独立的 SDK `batch` 调度器；
- 源码/数据/Mock/descriptor/knowledge 快照和冻结身份。

Wright 不拥有设备、不持久化 input journal、不启动代理、不写最终报告。作者
代码在独立 attempt 内运行，所有副作用通过 Engine attempt token 进入同一条
准入和清理链。

作者运行时在模型推理前创建动作 inputId。Engine 先查询这个请求的原回执，再
捕获或推理；作者请求哈希与最终原生命令哈希绑定同一个 NativeInput。`wait/finish`
只保存模型决定，不制造原生回执；响应丢失后查询原结果，不重新推理为另一个动作。
推理中断且没有完成结果时明确返回不完整，新的尝试需要作者发起新的动作。

原生作用域由 canonical descendant AST 表示真实后代关系，不能由矩形包含推断；
观察的 `origin` 必须绑定生成它的 hold 与完整原生连接摘要，包含硬件、平台、boot、
provider、journal、controller、接入记录和连接代际。释放控制权后重新取得 hold，或
更换连接来源，原观察立即失效；时效和相同 provider/epoch 不能代替这项绑定。
控制探测和观察准入共用同一连接投影，采集结束还要核对来源没有变化。Wright 的
稳定等待同时比较 origin 和隐私规则指纹；它们改变时终止本次等待。原 inputId
回执查询仍先于新输入准入，不重放原输入。摘要只是非秘密控制元数据，不是凭证。
独立的旧 `scope[]` 参数已删除。每份原生观察必须
声明 `treeStructure: hierarchical | flat`；两次采集结构必须一致，声明随观察身份
和 tree/screenshot 引用一起存储。三端执行器均实现真实层级；Harmony 使用
UiTest 整树快照，截图前后核对有效快照，并按原生 accessibility/window/hash
身份绑定输入，不逐节点拼装层级。该路径的模拟器与真机验收仍须分别完成，见
[平台采集边界](../third_party/harmony-capture.md)。平面观察不额外禁止无层级关系的全局
唯一节点读取、输入和检查；链式 Locator、带 descendant 的等待／断言／截图和
container 自动滚动明确返回
`UI_HIERARCHY_UNAVAILABLE`，检查记为 `unverified`，不制造父子关系或假通过。
全屏自动滚动仍要求真实、稳定的 surface 和明确键盘状态。Harmony 原生 Capture
没有键盘字段；Go Provider 从同一 HDC target 的窗口表补充可见性，以原生
capture 前后的硬件身份和原生 hello 中的 provider／journal／controller／epoch
身份夹读约束归属，不重复传输完整历史 journal；接入记录
含真实 boot 时还须在两端匹配它，没有 boot 读取能力不阻断这项只读元数据。
这项连接身份校验不能替代未知输入恢复所需的独立运行环境边界。
附加探测失败只保留未知，不丢弃 capture。两次有效且相等的读数才能进入最终
观察，未知状态不能默认关闭；身份夹读不保证窗口表与截图 UI 状态原子一致，
也不代表全屏滚动或本次夹读已通过运行验收，详见[能力边界](CAPABILITY-MAPPING.md)。
原 Demo 的跨端 scope 义务继续保留；有层级实现和本地合同检查，不代表这些
功能已经通过实际设备验收。

原生 `visible` 是元素自身的可见／可命中事实，不继承成子元素的隐藏状态；
XCTest 的不可命中结构节点可以包含真实可见的子元素。Locator 滚动与采集保留
目标自身可见性、祖先 enabled、视口与祖先几何裁剪，以及两份独立稳定采集；
不根据父节点的 `visible=false` 否定子元素的原生事实。

### Native Executor

Android、iOS、Harmony 只实现平台执行窄协议：hello、observe、input、journal、
fence、diagnostics。系统身份、签名、安装、forward、Runner/UiTest 进程由 Engine
准备和回收。Native App 不提供第二状态服务、pairing ticket 或业务 verdict。

原生控制不使用自建设备 mTLS 或每次接入的 Keychain 设备凭据。Android/Harmony 执行器只监听设备 loopback，经本次拥有的 ADB/HDC 转发访问；iOS 模拟器使用本机 loopback，真机使用官方 CoreDevice 对精确 UDID 返回的已配对 tunnel 地址。HTTP 窄协议的接入还须核对协议/源码 hash、provider/journal/controller 和连接世代；controller binding 是归属标识，不是认证口令。平台调试信任、开发签名、可选 HTTPS 抓包 CA、本地证据加密和 Engine 客户端权限各自保留独立职责，见[设备准备](NATIVE-PREPARATION.md)。

### Network Core

Network Core 只保留协议实现和数据处理：HTTP/1、CONNECT TLS MITM、HTTP/2、
gRPC unary/descriptor/typed patch、WebSocket frame、压缩、trailers、匹配和
Mock 响应。它不能自行拥有 listener、CA、session、scope 或 cleanup；这些由
Engine Netplane 调度。

`proxyroute` 是通用的设备到代理连接管理：只持有地址、端口、设备／连接身份、
映射和关闭证明，不持有目标 App、账号、登录、搜索或业务 Mock 规则。
Netplane 在上层关联 session、binding 与 run；作者项目和 Demo 定义业务路径。
纯抓包只需独立监听，不依赖 native 控制准备或 Mock。

手工抓包会话与自动化用例的网络生命周期分开。自动化用例取得专属、不可变的
客户端入口；规则 binding 可以在同一个用例内更新，不能把下一用例接到上一
用例的入口。用例结束须关闭入口、连接、上游 Transport 和流量证据生产者，
关闭未确认时不继续下一用例。Engine 与代理内核共用，活跃自动化入口按设备
并发数增长，不按累计用例数增长。

自动化入口交付给冻结定义中声明的被测 App。已关闭入口的端口只隔离到所属
运行的受管理客户端退役，不永久排除历史端口。运行收尾须取得真实的 worker
退出／操作关闭事实，以及对应 App 已结算的终止事实；没有已有的有效终止
回执时，通过同一 Authority 输入链关闭该 App 进程，不清除 App 数据。
未知输入和未确认终止不能伪造为退役，也不能释放相应端口。未交付自动化入口
的 UI 任务与手工抓包不增加 App 终止行为。入口仍声明 `route-only`，不声称
认证了设备上所有 App，也不把代理入口归属等同于任意后台任务的因果证明。
当前源码已实现上述生命周期。定向检查覆盖旧连接隔离、HTTP/2／WebSocket
生产者关闭、取消及未知输入，以及 300 条用例在 3 个设备归属下分批并发运行后的
资源回收和运行结束后的端口复用。这些检查使用隔离的本地传输与执行器，
匹配候选包的三端 Demo 运行仍须单独验收，不能由定向检查替代。

取消先停止普通作者操作。已经交付自动化入口的运行若没有活动或未知输入，
保留原持有者和世代，供运行收尾经过同一输入链终止被测 App；该操作必须使用
事先固定的退役输入 ID，核对冻结 App、定义、设备及已关闭的生产者。它不是
取消后的普通输入许可。有活动或未知输入时仍执行原生停止与隔离，不能为了
回收端口改写结算或跨世代派发。每台设备独立完成收尾，一个设备失败不能
让其他设备跳过清理。

## 当前树状态与禁止回退

当前 `main` 已经是 clean-rebuild 的 Engine-only 树，不存在旧 main 的
`Service`、`@vilox/device`、`NetworkWorker`、旧 proxy owner 或旧 migration
reader。后续代码不得重新引入以下逻辑：

- 任何本地 DevicePool、DeviceSession、DeviceLock、输入 journal 或报告 writer；
- 任何 NetworkWorker、旧 proxy owner、旧 CA/session lifecycle 或 8899 接管；
- 任何 schema/migration/兼容请求名、旧 MCP alias、旧 workspace fallback；
- 任何 `if (engineClient) ... else oldOwner` 双路径；
- 任何没有 Engine receipt 的 native 或网络副作用。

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

没有给定 Mock 时，规划器可以根据显式需求、预期、操作路径和项目接口上下文，
在同一份结构化输出中提议 Flow 与 Mock scopes。已有 Mock 必须保留；规则经
规范校验，Flow 必须引用同一 scope 中的规则并声明必需的网络命中检查。
这些规则随草稿编辑、试跑和冻结进入同一快照，不直接应用到手工抓包会话，
也不代表已经捕获真实请求或验证通过。

`verification.submit` 的新目标在 `execute:false` 时可以不连接设备，先生成供复核的草稿；它不占用设备、不创建运行，也不产生通过报告。实际执行及已有冻结用例的设备矩阵规划仍要求明确选择设备。项目源码和需求附件由 Engine 的 `LoadContext` 读取，保留原文件路径、内容哈希和提取文本；Office、CSV、XMind 只作为有界文本上下文，不运行公式、脚本或外部链接。

同一 Flow 用例的新增需求通过 `verification.submit` 的 `baseCase:{caseId,revision}` 明确续写，不能混用冻结回放的 `caseId` 或 `definitionHash`。Engine 在规划前读取该工作区的完整底稿、输入值、Mock、既有义务与历史上下文，再重新读取声明的源码／知识路径；遗漏路径声明时继承原声明，显式空数组清除显式声明并使用当前默认知识目录。旧文本仅是历史事实，不冒充当前源码。TypeScript 底稿继续由作者源码迭代，不自动转成 Flow。

草稿公开携带 `revision`；编辑、草稿试跑、引用草稿冻结与导出都必须指定 `expectedRevision`。规划结果把完整草稿和上下文一次 CAS 保存；期间被编辑就报 `REVISION_CONFLICT`，不覆盖、不自动重基。试跑和冻结还在最终提交事务中核对相同草稿版本。导出始终使用精确版本的一份内存快照。纯 `collectionId` 冻结仍是作者 TypeScript 收集路径，因其引用不可变定义而不接受草稿 revision。同 case 后续冻结递增 version，旧定义、运行与报告保持不变。

Mock 数值在 Engine 的存储、续写合并、给定规则冲突比较和 ZIP 导出中保留原始 JSON 表示。Studio 编辑器和 JavaScript 作者运行时遵守 JS 数值边界：安全整数与普通有限小数正常使用，无法安全表示的整数或非有限数明确拒绝，不能舍入或转成 `null` 后保存／冻结。Worker 在读取收集请求、合并每个项目／MockSet 来源及发布快照前都核对同一规则；失败返回 `UNSAFE_JSON_INTEGER`，不发布定义。不得为绕过校验改变业务字段类型，ProtoJSON int64／uint64 的十进制字符串仍按其协议使用。导出保留原文不等于所有 JSON 数值都能重新收集到 JavaScript。

续写的 `iteration` 保留原比较基线及完整输入、义务、具体检查、动作前缀和共享环境／Mock 差异；手工编辑也在最终保存事务前重新计算，不能靠保留同名 check 或二次续写隐藏条件变化。改变旧条件或无法可靠提取差异时，自动验证保存候选并返回 `review_required`，明确指定该版本的试跑与冻结仍可进行。自由文本 expected 不充当业务正确性证明。显式冻结 Flow 草稿时，CaseVersion.sourceDraft 原样保存该 revision 的源码、输入和 Mock 声明，并与草稿 CAS 校验在同一事务发布。后续保存以已接受的最新草稿修订为比较基线，iteration.baselineVersion 指向该不可变版本；baseCase 始终指向直接父修订。未冻结的试跑、手工保存和 AI 续写不会提升基线，旧候选的差异也不因后来冻结被改写。TypeScript 和独立 collection 不推测 Flow 来源。

列表、规划、收集、试跑、冻结和导出共用完整草稿读取校验：先核对实际存储 revision，再验证 canonical 对象与差异完整性，最后核对 payload 的 case／workspace／revision，才投影为收集字段。桌面只呈现服务端差异；保存期间继续编辑会保留后输入，试跑／冻结确认只提交已展示的精确 revision，编辑使原确认失效。

探索生成的路径以 `explorationOrigin` 记录实际 run、attempt、device、定义、证据与原始 revision；Attempt 的 `generatedDraft` 保存准确 case／revision。草稿和已封存 Attempt 在同一事务发布，失败不留下单边引用。编辑保留历史来源，但不把来源运行的结果赋予新内容。报告按来源身份打开草稿，版本已变化时明确区分原始与当前版本，不按标题猜测；探索仍是路径记录，业务预期另需声明与验证。

Flow 的字符串参数、Mock scopes 与源码共同保存、试跑和冻结。导出为一个 ZIP，包含 TypeScript、完整 Mock scopes 及合并现有配置的说明；导出不会改写作者项目配置，也不会自动将 Mock 应用到手工会话。

探索和 Agent.act 仅携带本 attempt 最近八条实际完成的公开结果作为上下文。
旧选择器、原生句柄和动作参数不进入历史；每次模型调用仍须取得当前观察。
录制只固化当前树中唯一的稳定选择器，并保留追加输入与替换输入的区别。
画布录制点击在派发前要求完整树，并把点击位置解析为唯一、已知可用且具有稳定选择器的语义控件。手工语义点击／输入提交前取得一次新观察，沿用原来的固定选择器验证完整唯一性、同一 App、控制来源、输入历史和敏感性；向 Engine 提交该选择器和新观察，由 Engine 再解析为原生句柄。截图下载不阻塞这次准入；目标缺失、歧义、未知竞争者或来源变化时，在输入之前停止并展示新观察，不切换备用定位。录制保存同一个选择器。普通坐标、按键焦点、手势和匿名句柄不自动迁移到新画面。
录制点击和输入均在派发前核对完整树与步骤可表示性；已知不可录制的输入保留草稿并拒绝派发，非录制手工输入不受此限制。准备阶段拒绝不显示输入成功提示，也不创建输入预约。新目标已知不可用时停止提交，未知字段仍交由原生最终检查，不能把占位 false 当作已知事实。
无显式容器的自动滚动不以可见装饰根推断全屏手势区域。目标已在层级中但不可见时，沿真实祖先从近到远选择范围内首个就绪的滚动区域；目标尚未物化时，从就绪候选按真实层级保留最外层区域，仅有一个时才可滚动。内部可滚动文本框不与其外层列表当成独立区域，多个独立外层仍须明确容器。自动选择外层不承诺搜索所有内部滚动区域，也不会在外层失败后擅自选一个内部区域。组合定位保留必要祖先范围：交集须同时满足，受限并集取各分支范围；不能界定范围时，已可见目标可直接返回，需要滚动则要求明确容器。祖先匹配交由 Engine，不在 SDK 重写选择器解释器。区域未就绪时只读等待，保持原预算；不重试已拒绝或未知输入。iOS 仅从冻结 XCTest 的 ScrollView／Table／CollectionView 类型声明滚动容器；未知类型不猜测。该事实不保证还有更多内容。显式容器必须为同一上下文的 Locator，指定区域仍须完整几何、稳定捕获和原生最终检查；平面树不能据几何补造祖先关系或消除嵌套歧义。
开始录制先创建普通 CaseDraft；每个实际成功结算且可固化的动作串行保存到该
草稿的精确 revision。页面离开或连接变化停止接收新动作，已准入动作仍只保存到
原工作区、原草稿。保存失败与原生结果分开处理，不能为了保存而重放设备操作。
响应丢失只保留原请求定位符，供 `request.status` 只读核查；浏览器不另存一份录制
源码或步骤，也不建立第二个录制事实源。
Engine 明确返回 `notAdmitted` 的输入仅撤销该次录制预约，不追加步骤、不使录制永久失败，也不自动重发；已存在的 planned 记录仍保留。观察超时、输入历史失效和隐私变化在持久准入之前被拒绝时携带该事实。响应丢失、未知结算或持久化错误不能推断为未准入，仍停止录制并保留原输入身份。

执行检查时，Engine 将当次实际作者预期与检查结果写入同一个 CheckResult 事务；动态参数、显式 null、网络来源要求及视觉基准身份均来自实际调用。模型复核只接收 attemptId/obligationId，由 Engine 选择该检查的可外发证据，并再次核对当前脱敏策略。缺少已执行预期、策略改变、证据不足或暂不支持的纯值／DOM 来源均明确拒绝；不从观察或历史结论猜预期。复核仅追加说明，不改变封存结论。截图按 evidenceRef/hash/imageIndex 绑定到实际模型图片。

### 抓包和 Mock

同一台或多台设备各自拥有 Engine Network binding。只看请求时只打开 capture，
不创建 Mock rule；需要 Mock 时从 Flow 生成 Draft，完成 schema dry-run、loss
report、review 后生成 revision。一个 MockSet revision 可以绑定多个设备，但
每个设备有独立 hit/response receipt。任何 listener、CA、scope、generation
冲突都 fail closed。

gRPC 转发保留请求实际声明的 `TE: trailers`。普通终端 trailers 与单一 HEADERS
结束的 trailers-only 响应分别记录，状态和消息始终来自同一实际终端 block；
缺少状态时保留缺失，不补成成功。流式 gRPC 保留原始数据和流式证据，当前
descriptor 解码及结构化消息 patch 的范围仍是 unary。

原生 gRPC 的协议分类只接受 `application/grpc` 或 `application/grpc+…`
ASCII 媒体类型，类型两侧只去除 HTTP 的空格／制表符，参数不参与类型判断。
抓包、终端形状、Mock 校验和界面使用相同边界；
`application/grpc-web`／`application/grpc-web-text` 按 HTTP 原始字节保留，
不套用原生 gRPC 的帧和 trailers。其他 `+json` 媒体类型仍按 JSON 编辑规则处理。

### 输入和停止

每个输入在 Engine 中先持久化 intent，再派发到 Native Executor。结果只有
rejected、settled、unknown；unknown 保留原 owner 和 fence，禁止重放。停止只
阻止后续输入，并等待或记录原生结算；进程退出、截图、ACK、手工确认都不能单独
解除隔离。

iOS 模拟器的独立恢复分为只读规划与人工确认后的运行环境重启。规划固定
精确模拟器、原 owner/hold、未知输入及当前签名产物；恢复须证明旧启动进程
已消失、新启动进程与新执行连接真实建立，才原子发布释放证明。原输入结果
仍为 unknown，不回放、不改写。重启命令结果不明时仅核查事实，不自动重发。

## 共享合同

- `Workspace`：项目、App、设备、Profile、Mock scope、knowledge roots；
- `Device`：稳定平台身份、transport、generation、readiness、capabilities；
- `Preparation`：artifact hash、签名、bootstrap、forward、process、receipt；
- `Observation`：captureSeq、App context、geometry、treeStructure、tree/screenshot evidence；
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
8. 交付主线程亲自复核最终源码、上下游契约与实际测试收据，修复发现的问题后再审。
   审查执行者按用户当次选择安排；Opus 复审在用户指定的实现阶段完成后进行。
   模型名称或评分不能替代问题闭环与实际验收证据。

当前实现与未完成项以[生成的实施矩阵](IMPLEMENTATION-MATRIX.md)和[权威需求源](requirements.json)为准。DOM/WebView、JSON 请求／响应结构化 patch、hooks 和 Agent.check 已有实现与合同／单元检查；最终三端设备和业务集成验收仍未完成。源码和构建不能替代实际安装产物、设备执行、断线恢复与发行收据，也不能直接据此宣称整体完成或评分达标。

当前原生 Demo 的跨端模拟器矩阵尚未全部通过。原生、Hybrid、真实后端／Mock、无线、多设备并发故障和最终 UI／发行产物分别验收，收据必须绑定实际源码、协议与安装产物。已有未知输入保持原结果；独立运行环境恢复证明只能关闭原执行源，不能证明未知操作成功，也不能替代新版本的功能验收。

生产设备平台只有 Android、iOS、HarmonyOS。内部 test double 位于 `engine/internal/testsupport/device/`，仅被 Go 测试引用，生产 CLI / Engine / Studio 不提供该运行模式或测试凭据。本次只保留普通日志与模型外发的基础密码／Token／Cookie 脱敏，用户仍可查看原始抓包；不增加隐私治理平台、审批或配置层。

## 具体迁移映射与删除门

Engine-only 生产入口的 RPC 映射固定如下；未列出的旧 operation 不得通过字符串
透传：

| 产品入口 | Engine RPC | 当前实现 |
|---|---|---|
| `device.list/readiness/prepare` | Engine device methods | 已由 Go Authority/Providers 负责 |
| `run/verification/explore` | `run.start` / `verification.*` / `explore.start` | Worker 通过 Engine contract 调用 |
| `network capture/Mock` | `network.*` / evidence | Engine Netplane 负责生命周期和 receipt |
| `report/history` | `report.get/export` | Engine sealed report 负责裁决 |

删除门必须是可机械检查的。当前树中下列搜索必须只剩文档或测试说明，不能出现
新的 owner：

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
`protocolVersion` 和 `schemaHash`，所有 TS、Go、Desktop、Android、iOS、Harmony
DTO 从 `contracts/schema.json` 生成。非 attempt 的 Wright API 通过
`VILOX_ENGINE_SOCKET`、`VILOX_ENGINE_TOKEN` 和可选 `VILOX_WORKSPACE_ID` 接入
Engine；缺少任一 host credential 直接失败。

### 原生采集与稳定准备合同

每次成功的 Engine observation 消费一次原生 capture。固定的原生实现保留真实的树前读→PNG→树后读，以及原有身份、完整值、窗口／几何、epoch 和资源释放校验；capture.source 绑定实际 journal 与 controller，peerTree 是另一侧已物化的树。Android 保留后树及其目标，iOS／Harmony 保留前树及其目标。Engine 验证平台算法、来源、两侧 canonical 节点与几何，再进行同次隐私分类和存证。该字段不是独立证明，也不扩大原有窗口／屏幕范围。

iOS 未取得配置 App 前台树时使用 screen-only-v1：空树、treeComplete=false、键盘未知，没有 peerTree，不能认证遮罩或据此操作。Harmony 两份完整 WM 表夹住同一次原生采集，一致且来源确认才发布键盘状态；不可用保持未知，明确换源则拒绝捕获。

Wright 两次独立 observation 的目标稳定等待、既有节奏和预算、完整 Selector 依赖解析以及输入前原生目标重验均保留。只有原生明确报告捕获期间 UI 变化，Engine 才在既有界限内重取只读采集；错误数据、传输错误、换源或取消不授权重试输入。源码检查与匹配安装包／设备／负载验收分别记录，不把静态调用次数换算成已测提速倍数。

### 工作台读取与通知

`studio.snapshot` 的 full 视图返回工作区、实时设备及历史资产；live 视图只返回工作区、设备、发现候选、手工占用和接入状态，不读取运行、用例或网络会话历史。每个视图都在同一个 SQLite 读事务内取得设备、占用事实和 asOf。live 的游标不能冒充用例编辑与验证所需的完整历史游标。

Mac 与 Web 共用每次工作区访问的一个串行刷新协调器。三种已经核对为仅改变实时事实的事件使用 live：`device.control_changed`、`device.presence_changed`、`discovery_candidate.updated`；其余事件保守请求 full。同一批 full 覆盖 live，SSE 保留原有 80ms 有界合并，操作后的读回与首次连接立即请求。请求开始后到达的变化必须由后续真实读取覆盖；旧工作区、断线和已销毁协调器的迟到结果不得发布。该机制不缓存输入资格，也不另建状态事实源。

鉴权逐次读取当前权威 principal；派生的 SQLite tokenHash 索引只改变查询成本，不缓存权限或延迟撤销。纯只读 CAS 仍在事务内校验，但没有状态变化时不发布空事件；真实写入与显式事件继续通知订阅者。
