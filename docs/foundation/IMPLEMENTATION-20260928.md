# 底座实施与验收记录 · 2026-09-28

本地检查点：`main@33e89e0631da645036c88e8bd36631d7c5fa2613`，未推送。本记录所述底座实现是检查点之后的工作区改动，不能用该提交号代表最终实现版本。MTest 仍限于哔哩哔哩测试。

## 已落地的代码

| 层 | 实现 | 当前边界 |
|---|---|---|
| Android 采集 | 固定 ARTEMIS 源码适配，多窗口、Compose 语义、原生节点路径、裁剪前后 bounds、完整性与手势结果 | 默认不静默切换系统 dump；不是完整 ARTEMIS Agent |
| 执行合同 | 共用现有 runtime/SDK/CLI/MCP，单设备租约、快照引用、回执；减少重复的动作前取树 | Driver 仍在动作前验证上下文；unknown 不重发 |
| 无界面回归 | Playwright Test 公共 fixtures/step/reporter，严格 JSON case，多个设备分片，同一 worker 复用会话 | UI 断言已接；业务网络断言尚未接入 runner |
| 可选 Jev | 固定 droidrun/mobile-jev 策略源码，`--agent off|jev`，明确输入值，动作走同一底座 | 本轮仅离线模型协议测试；未发起 TypeSafe 在线模型请求 |
| 网络 | 独立 Go PB codec，Python 3.12 / mitmproxy 12.2.3 受管进程，不可变规则、每设备/运行/尝试隔离 | 真实本地 HTTP/TLS/HTTP2/gRPC 测试通过；尚未替换工作台默认旧代理 |
| 来源与协议 | 固定源码及许可、11 个原始文件哈希、生成的设备输入/case/Mock JSON Schema | 适配源码与原始文件分开；不手改生成 schema |

## 本地检查

- TypeScript 全量：330 项，329 通过、1 跳过、0 失败。跳过的是既有知识来源测试 `failed upstream resolution never unlocks raw source search`。
- 上述全量包含两个真实本地代理进程隔离测试，以及 TLS+HTTP/2+gRPC unary 改写与 trailers 保留测试；不是 fake proxy。
- Go `go test ./...` 通过。曾从项目根误执行一次，因根目录不是 Go module 失败；随后在 `network/` 正确运行通过。
- TypeScript、device-kit、现有 Web 构建通过；Web 仍有大于 500 KB 的分包告警，此轮没有交付新的工作台 UI。
- Android APK 编译与签名校验通过。最终 collector revision 9 增加派发时间预算，防止已超时但仍排在主线程上的手势延迟执行。
- 原始源码锁哈希复核通过；当前 tracked diff 的 `git diff --check` 通过。

## Vivo 已取得的证据

设备 `10AC5710QH0014Q` / V2183A。仅哔哩哔哩页面观察、搜索导航和滑动，未改代理/证书、未输入搜索词或操作账号数据。

| 项目 | 结果与口径 |
|---|---|
| revision 7 导航 | 首页搜索入口到 Compose SearchPage 成功，树与截图独立确认 |
| revision 7 初始取树 | 100/100 完整；P50 731.9 ms、P95 1324.7 ms。但中间插入过一次截图观察，保留为初始记录，不作为干净性能对比 |
| revision 8 搜索页取树 | 100/100 完整，P50 69.7 ms、P95 95.5 ms |
| revision 8 首页取树 | 100/100 完整，P50 70.7 ms、P95 465.7 ms |
| revision 8 连续滑动 | 四次均完成；前后 App 内容树均变化，整批动作约 1.2～2.9 秒，不能混称为取树延迟 |
| 无界面导航回归 | 6/6 通过，约 14.0 秒；三轮首页→搜索页→首页，同一 session、一个 worker，未每条重启 App |

取树计时由主机 `performance.now()` 包围真实 RPC，包含主机往返、树处理及证据落盘；是热会话、不含截图。revision 8 两组采样期间未插入其他设备请求。首页动态内容导致 P95 高于搜索页。

性能修复有来源依据：ARTEMIS 原版依赖 Android 无障碍缓存；本地 Android SDK `AccessibilityCache.onAccessibilityEvent` 会按窗口/滚动/内容/文本事件失效节点。本次移除每次全量清缓存，保留显式冷缓存诊断和动作前目标刷新。没有复用以前保存的完整树冒充新观察，也不声称返回的是系统原子快照。

这些数字不证明优于 ARTEMIS 原版、mobilecli 或 gradation_air。相同页面、树范围、缓存策略、等待条件的外部对照尚未完成，不把 revision 8 性能采样直接改名为 revision 9。

最终 revision 9 已安装，手机 APK SHA-256 与本地构建一致：`018a51680236913b8d3438530c354b9df1c245b3db71903db69f4caa0b73ea14`。重复连续导航 **6/6 通过，13.756805 秒**；实际树回包确认 revision 9、`framework-events`，六条使用同一 session。运行后所有本轮 session 已关闭，ADB forward 列表为空，受管 runtime 正常退出。证据：`vivo-final-package.json`、`vivo-navigation-result-rev9.json`、`vivo-final-sessions.json`。

原始证据位于任务目录 `work/mtest-implementation-20260928/`：`vivo-rev8-search-100.json`、`vivo-rev8-home-100.json`、`vivo-rev8-swipes.json`、`vivo-navigation-result-final.json`、运行目录及测试日志。抓包和手机产物不纳入源代码提交。

## 尚未完成

- Android 动态页面与原始上游/旧测试工具的同条件性能门槛；冷启动、长时运行及异常恢复矩阵。
- 天马上报 click、框下 PB、评论下载页布局的端到端独立断言；不能把导航通过当成广告测试通过。
- 新代理接入 runner/桌面、设备代理恢复、受管 Python 随产品分发。
- GPT/视觉策略及模型预算管理；当前 Jev 可选策略的实际在线回归。
- iOS 模拟器底座诊断已通过，见 [iOS 验收记录](IOS-SIMULATOR-20260928.md)；真机、哔哩哔哩业务及树完整性仍待验证。Harmony NEXT 可执行驱动未完成，上游风险见 `HARMONY-AUDIT.md`。
- 工作台整体重设计、场景字段知识与用例导入收口、团队基线与完整发布包。

主线程已检查实际改动、合同生产/消费路径、未知结果不重放、缓存更新与回执判定，并修复检查中发现的手势异常、延迟派发、取消结果和进程清理问题。此记录是底座阶段交付，**不是整个产品完工声明**。
