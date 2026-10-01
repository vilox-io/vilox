# App 日志当前验收状态（2026-10-01）

三平台主进程日志现在同时支持 recent 和有明确时长／captureId 的 bounded follow。当前使用入口及业务限制见 [CMP 自动化说明](CMP-AUTOMATION-READY-20261001.md)。

| 当前证据 | 结果 | 报告（/Users/aeatho/Documents/Codex/2026-09-21/https-github-com-tianyucodings-jevharness-https/work/vela-enterprise-goal/app-files/public-push-integration/） |
| --- | --- | --- |
| Android／iOS／Harmony 的 SDK、CLI、MCP、精确取消、恢复读取和关闭 | 各 5 阶段 passed/closed，cleanupErrors=[] | android-logs-follow-real-cancel、ios-logs-follow-real-cancel、harmony-logs-follow-real-cancel 的 report.json |
| 完整 Node 回归 | 623/623，零跳过 | cmp-whole-node-delivery-final.log |
| 固定分发入口 | 以独立入口终态为准 | /Users/aeatho/Documents/Codex/2026-09-21/https-github-com-tianyucodings-jevharness-https/work/vela-enterprise-goal/READY/acceptance.json |

请求 follow 必须给出 logs_32hex captureId、1–120s durationMs 及至少多 1000ms 的 timeout；近期模式保持最多 10s 读取预算。第一停止原因不会被 SIGTERM 后追加 stdout 改写；精确取消只中断相同 captureId，原进程实际结束后才复用现场。App 进程／启动身份变化拒绝，未回退全局日志。

complete:false 始终保留；空日志不是事件不存在的证据。任意主机崩溃后的日志通道恢复、长耐久、业务事件完整性未因此通过。Android 临时 USER CA 已移除，各 CMP 的真实包和业务证据条件独立记录。分发产物已包含文件／follow 接口；旧文档中的“仅日志查询、没有文件”属于旧快照。

以下为历史原始记录，其中 HEAD、测试数和缺口均是当时状态，不覆盖本页当前状态。

## 历史验收过程（原文保留）

# App 近期日志验收 — 2026-09-30

本轮完成所选 App 主进程的有界近期日志查询，覆盖 Android、iOS Simulator、Harmony 的 SDK／CLI／MCP 和真实 Mac 桌面面板。当前 Codex 直接实现并复核最终源码。完整企业级产品目标仍 ACTIVE；本轮不代表文件 API、持续日志流、真实哔哩哔哩广告链或上游全面对等已经完成。

工作区 mtest，main@714da0703fffb76b58dea3bf2af9c0d5b791d8ea；既有 dirty 保留。无 Pi／新代理／物理设备／Git 交付／CA 信任修改／生产部署／Applications 替换。Demo 是独立基础夹具，业务范围仍仅哔哩哔哩。Mac 已按用户确认保持开盖唤醒。

## 最终契约与修复

- AppLogRequest 严格拒绝未知参数；1–120 秒、100–10000ms 的整次读取预算、最多 262144 字节／1000 条。预算覆盖进程身份、时间、读取和连续性检查；退出确认可能额外消耗清理时间。
- Runtime 串行回执、取消句柄与底层 pending 所有权绑定；原生超时后主动取消，驱动未返回时不释放句柄或租约。close 中止读取并等待清理。相同请求编号读取已保存回执，不再次采集。
- 有界 Unix 主机进程组执行 SIGTERM／SIGKILL 并确认退出；首个停止原因保持。实际正常／取消／超时／关闭后远端单次查询进程检查为 0，未把本地主机清理等同于任意远端崩溃恢复保证。
- Runtime 和 HostSessions 验证 App、来源、PID、时间、数量、字节及 SHA256；外来／异常扩展结果不进入 UI。严格 UTF8 只允许字节上限导致的合法未完成尾字符，损坏字节拒绝。
- Android 检查当前用户、主进程 cmdline／UID／start ticks，读取 logcat -d。iOS Simulator 检查 WDA activeAppInfo 和 ps 启动时间，读取 simctl log show。Harmony 使用可读取的精确进程身份和 Toybox ETIME 保守启动上界，读取 hilog -x；身份或时间不确定则拒绝，不回退全局日志。
- 公共日志 schema 与 Node 进程实现分离；桌面浏览器使用纯契约。面板明确手动读取，失败及非法范围清除旧值，现场切换卸载旧请求接收者。
- complete:false 始终保留；空日志不能证明事件未发生。启动时间保守边界可能排除首秒记录，不声称完整事件通道。

涉及源码：packages/device/src/app-logs-contract.ts、app-logs.ts、三平台 Driver、Runtime、operations／SDK／CLI／public-protocol／capabilities；HostSessions／service；web 的 AppLogsPanel 和现场接入；13+1 日志回归、HostSessions 回归及实际验收脚本。最终22文件哈希与复核说明：app-diagnostics/reviewed-logs-source.json。实际检查了最终相关源码、diff、上下游和验证证据，修复发现后重新检查；不是采用执行器自述替代复核。

## 最终检查

| 检查 | 结果 | 证据（work/vela-enterprise-goal/app-diagnostics/） |
| --- | --- | --- |
| 完整配置 Node，并发2 | 583/583，零失败／零跳过，39.305s | final-full583.log |
| Mac 内嵌 Node 的日志／HostSessions／server | 38/38，零跳过 | electron38.log |
| 类型与网页 | check、TS／Web 构建通过 | final-check.log、final-build.log、final-web.log |
| Git whitespace | 通过 | diff-check.log |
| Mac 包 | 8项通过，未签名／未安装 | packaged-check.json |
| Mac 逐字节 | 88 backend JS＋48 device JS＋98网页，electron main、Go、helper APK／manifest 对应 | packaged-byte-readback.json |
| 独立安装消费者 | 366文件，tar SHA512／长度、安装及生成来源全部一致；strict 类型通过，无 skipLibCheck | consumer-provenance.json、consumer-strict-types.log |

原公共协议已存在的 lease／forward Node externalization 和 Vite chunk-size 提示仍存在；本次新增的日志 Node 依赖已移出浏览器契约。未将构建提示说成零提示。

## 最终真实模拟器

每行均7阶段：SDK捕获与回执去重、非法参数前置拒绝、CLI、MCP、实际取消、100ms整次预算拒绝、关闭中止读取。UI动作0；closed／routesUnchanged=true，查询进程检查0，cleanupErrors=[]。

| 来源 | 平台 | SDK条数／字节 | 报告 |
| --- | --- | --- | --- |
| 源码 | Android emulator-5560 | 29／6683，未截断 | android-1790788514389/report.json |
| 源码 | iOS C341D1E4-D9A3-4336-BBF0-891F2AE0D3F4 | 199／261549，截断 | ios-1790788514388/report.json |
| 源码 | Harmony 127.0.0.1:5555 | 400／47168，未截断 | harmony-1790788514389/report.json |
| 独立安装 | Android | 24／4818，未截断 | android-1790788860838/report.json |
| 独立安装 | iOS | 134／178122，截断 | ios-1790788766267/report.json |
| 独立安装 | Harmony | 399／47204，未截断 | harmony-1790788766268/report.json |

Demo日志只证明该基础通道被执行，不证明哔哩哔哩事件或业务行为。iOS截断被明确报告。

真实桌面：source-1790788250991、packaged-1790788719183 各5阶段通过，包括实际日志读取、非法范围、读取回复失败清除旧值、不自动重试、显式重新读取和旧现场回复隔离。Mac 正常退出，无人工清理；pageErrors／cleanupErrors=[]，代理、forward、reverse恢复原值。两张截图已实际视觉检查。受控只读 workspace 展示加入 Demo 项目，私有 work记录引用真实 debug会话；产品仍过滤Demo，不作产品准入或广告通过证明。

## 上游证据与保留失败

mobilecli 固定03be42d41fb8173203498222f24325073fcdf04a 的 StreamLogs 与文件实现对应仍见 native-menu/upstream-files-logs-source-map.md；Vela当前有限查询不同于其持续tail，未宣称完整对等。Harmony Toybox与Linux固定源码、实际命令帮助、精度推导及镜像限制见 app-diagnostics/harmony-time-source-map.md。不是宣称模拟器二进制与被读源码逐字节一致。

保留首轮 Harmony harmony-1790786197490：/proc/uptime拒绝、getconf不支持，因此未采集，closed=true。此后使用经过源码核对的ps时间契约。集成脚本前几轮因把公共RPC拒绝误当receipt、错误CLI flag、CLI嵌套result读取而失败，均正常关闭；source-1790787981003 因复制的WebView按钮定位错误在0阶段失败。早期完整配置测试新增fixture把可选未设置的recoveryRequired误断言为false，已修正为既有布尔语义，最终完整重跑通过。全部原报告／日志保留，不作产品通过证据。

## 尚未完成

App 文件 API；持续日志tail及任意主机崩溃后的远端流恢复；更长耐久／其他平台故障矩阵／相同条件上游P95；完整桌面业务与真实哔哩哔哩广告Mock／网络／曝光／点击自主链。真实业务仍缺指定Android USER-CA准备授权、iOS／Harmony模拟器哔哩哔哩应用。当前 unsigned Mac artifact 与基础三tgz包含日志查询，未发布／部署；文件功能尚未在其中。模拟器保留，不因本轮结束重启。

下一阶段文件只读接口必须使用真实App container/run-as身份和描述符级containment；不能用字符串前缀／一次realpath充当抗竞态保证。Go1.27 os.OpenRoot可作为iOS主机容器的实现候选，但仍须普通文件、输出上限、软链逃逸、重命名竞态及包装路径验收。Harmony dataDir为空仍须权威映射，Android Demo不可debug仍须明确拒绝。
