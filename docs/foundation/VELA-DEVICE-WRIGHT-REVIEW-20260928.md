# Device / Wright 分层复核与修正

结论：基础能力栈包含 Device 和 Wright，但不是同一层。Device 为三端设备连接、观察、动作、会话和回执；Wright 依赖 Device，管理用例、定位器式接口、时间预算、独立断言及报告。两者均不强制依赖模型或桌面工作台。本文不是“底座全部完成”或性能领先的声明。

## 本轮源代码对照

| 项目 | 实际参考位置 | 采用及边界 |
| --- | --- | --- |
| [mobilewright](https://github.com/mobile-next/mobilewright) | 本地提交 0b59dc25a466ba8539e54be8b9478f1d6ab734e4；packages/mobilewright-core/src/poll.ts、expect.ts；packages/test/src/fixtures.ts | 定位、等待、断言与 fixture 分责。没有直接复制其超时循环：Wright 还需要整条用例的截止时间，防止晚到模型决策继续操作 |
| [agent-device](https://github.com/callstack/agent-device) | 本地提交 16e07572ab28227563fd76ab062cb375c4b7e1db；packages/contracts/src/interaction-guarantees.ts；docs/agents/selector-capture.md | 共用状态和交互保证合同；控制缓存与真实观察、动作派发与测试通过的边界。声明能力不等于证明各原生通道都满足 |
| [mobilecli](https://github.com/mobile-next/mobilecli) | 此轮再次核对项目；上轮已对照 daemon/protocol.go | Vela 主机协议已采用 JSON-RPC 请求/响应格式；不代表方法互换或原生取树提速 |
| [Midscene](https://github.com/web-infra-dev/midscene) | 此轮核对项目功能定位 | 是 GUI 智能测试参考，不作为无模型设备层的必需依赖；本轮没有声称复刻其视觉执行能力 |

不是以 README 罗列项作速度排名：本轮仅核对相关源码与公共层合同，未对四个项目逐行审计或重跑跨设备基准。

## 已修正的实际问题

1. Device wait 与 Wright 错误复核重复判断状态：新增无 IO 的 `condition.ts`，从 `/selectors` 导出，共用匹配/不匹配/证据不足/歧义结果。区分隐藏与不存在；零面积控件不再判断可见；状态未知不猜测。容器尚未出现时继续在既有等待预算内观察，不提前当作明确失败。
2. 等待定位找到树中第 500 项之后的控件，返回紧凑快照却裁掉引用：wait 返回最多 3000 节点完整视图。超出预算仍不绕过引用授权。
3. cancel 只影响当前操作，已排队请求会重置取消状态：新增会话取消代次，拒绝取消前已经排队的请求；取消后新请求仍须通过状态/恢复检查。
4. SDK 并发 close 会重复调用并竞争关闭连接：共享关闭 promise；未成功关闭时保留客户端，方便查回执和再收尾。open 参数在连接服务前校验。
5. Wright 将用例超时重复用作每步预算，模型调用不受完整预算限制：独立 `budget.ts` 负责单调时钟总预算；显式动作、步骤包装器、决策、断言都检查同一截止时间。迟到结果不能启动下一次设备请求。
6. 超时且设备操作未结束：发出取消，最多额外等待 1500 ms；保留不确定结果和设备占用。不能撤销已派发原生调用，不能强制终止不合作的外部模型服务。
7. 报告可能在 runner 异常或遗漏 case 时保留 passed：核对执行器终态、计划用例与已结束用例、断言附件及快照证据，异常不能汇总为 passed；格式异常附件也不能导致报告崩溃。
8. Wright fixture 增加手机 `screen`，使用已有定位/断言 API；不使用浏览器 page，不引入另一个模型或设备驱动。

实现检查主线：selectors/condition → runtime wait/batch/act → SDK → Wright execute/budget → Playwright fixture/report。没有修改工作台界面、广告业务规则或原生 Android/iOS/鸿蒙传输实现。

## 当前能否媲美

| 维度 | 当前结论 |
| --- | --- |
| 无模型设备原语、SDK/CLI/MCP、会话与回执 | 已有可独立运行实现和本地集成证据 |
| 不确定动作不重放、单设备占用、完整观察才断言不存在 | 是明确设计约束，已覆盖相关本地行为测试；不是独有创新或三端完全证明 |
| Wright 自动等待、fixture、断言、报告 | 核心链路已有，公开定位器/断言范围仍小于 mobilewright 的丰富 API |
| Android 动态页面稳定性 | 历史真机滑动后取树超时仍未闭环；本轮没有运行设备，不能宣布问题消失 |
| iOS 上手与分发 | 执行实现存在，签名/Runner 准备仍依赖本地条件，未完成全自动安装体验 |
| 鸿蒙 | 正式产品适配仍为 not_implemented；不能以此前隔离原型视为已接通 |
| 统一事件订阅 | daemon 尚未实现统一订阅/断线补读；工作台事件和视频预览不能替代此合同 |
| 广告网络/PB/Mock 验收 | 尚未全部进入 Wright 的 headless 回归；不属于 Device 原语层 |
| 速度、长时可靠性、多机覆盖 | 没有同条件完整对照，不能声称已经胜过开源项目 |

因此：结构具备方向上的可比性，完整度和可靠性证据尚不足以宣布整体媲美。下一阶段应以具体平台缺口和实测验收为依据，而不是继续增加命令名称。

## 验证

本轮日志与变更快照：`work/vela-device-wright-review/`（位于仓库的上级任务目录）。

- `npm run check`：类型与 Web 类型检查。
- `npm test`：完整本地回归；新增共享状态、延迟容器、长树目标、取消排队、晚到模型、超时后延迟 callback、未结束原生调用保持占用、并发关闭、错误报告和真实 Playwright screen fixture 测试。
- 独立包安装：`node scripts/verify-layer-packages.mjs` 在源码仓库外安装 tarball，验证 SDK、设备资产校验、daemon、MCP 13 个工具。
- 本轮以假设备驱动执行真实 socket、CLI/SDK 和 Playwright 子进程，未操作真机/模拟器，没有调用模型服务。
- 最终 diff 与调用链已由当前主执行者复核；`git diff --check` 通过。未提交、未发布、未重打桌面分发包。

最终本地结果：353 项，350 通过、3 跳过、0 失败。仓库外 tarball 安装与 13 个 MCP 工具验证通过；此计数不代表真机或生产环境验收。
