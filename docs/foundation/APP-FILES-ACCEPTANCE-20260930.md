# App 文件当前验收状态（2026-10-01）

当前执行／复核为本会话 Codex。三平台完整传输的 SDK／CLI／MCP 和 HTTP 路径均已完成基础模拟器验收；不是四个 CMP 业务通过证明。当前使用入口、包条件及平台限制见 [CMP 自动化说明](CMP-AUTOMATION-READY-20261001.md)。

| 当前证据 | 结果 | 报告（/Users/aeatho/Documents/Codex/2026-09-21/https-github-com-tianyucodings-jevharness-https/work/vela-enterprise-goal/app-files/public-push-integration/） |
| --- | --- | --- |
| 配置完整环境 Node 最终回归 | 623/623，零跳过，29.998s | cmp-whole-node-delivery-final.log |
| 原生引擎 race／vet | 通过，race 非缓存 13.405s | cmp-native-race-final.log、cmp-native-vet-final.log |
| Android 完整 HTTP 上传／独立全量下载／精确取消／原回执／清理／后继租约 | 9 阶段 passed/closed，cleanupErrors=[] | android-http-export-stable-reviewed/report.json |
| iOS 同项 | 9 阶段 passed/closed，cleanupErrors=[] | ios-http-export-reviewed/report.json |
| Harmony 同项 | 9 阶段 passed/closed，cleanupErrors=[] | harmony-http-export-final-reviewed/report.json |
| 中断 Harmony 原资源恢复 | passed/closed；原未完成 run 未伪造成功 | harmony-http-interruption-recovery/report.json |
| iOS 基础换包链 | 旧→新→旧，实际版本／可执行文件哈希回读；自有临时模拟器已删除 | cmp-ios-install-reviewed-v3/report.json |

HTTP export 的最后一个有界 chunk 等到内容哈希、证据及会话 ownership 释放后发送；空文件同样延后响应。客户端断连在原证据／资源结束前保持 busy。三项时序回归包含在最终完整 Node 回归中。

Harmony sharefs 不支持已要求的原子发布，验收明确选 direct；没有改权限或静默回退。日志 follow 与文件全部接口已进入独立分发产物；固定入口的终态／指纹以 `/Users/aeatho/Documents/Codex/2026-09-21/https-github-com-tianyucodings-jevharness-https/work/vela-enterprise-goal/READY/acceptance.json` 和 `release-ready.json` 为准。包检查新增实际 workbench CLI 启动，避免只核对 Device/Wright 导出而遗漏服务依赖。

Android 临时 USER CA 已移除；不存在“还在等待此前 CA 授权”的当前阻塞。iOS/Harmony 真实 Bilibili 模拟器应用、各场景对应最新源码的新老包及业务覆盖仍缺。广泛故障／耐久／上游 P95、完整桌面业务保留在 ACCEPTANCE-LEDGER，不阻挡当前四会话使用 CLI/MCP。

以下是历史原始记录，包含当时的 HEAD、测试数字、产物和缺口，只供追溯，不能覆盖上面当前状态。历史失败报告未删除或改写。

## 历史验收过程（原文保留）

# App 文件验收记录（2026-09-30）

完整 Vela 企业级、上游对等、电脑版和 Bilibili 业务目标仍未完成。当前 Codex 直接实现并复核；main@714da0703fffb76b58dea3bf2af9c0d5b791d8ea，保留既有 dirty。没有 Pi、新代理、Git 交付、物理设备、CA/权限变更、部署或替换 Applications。

各节按阶段保留历史记录；当前 Android 公共适配与最新验证以末节为准。

## 原生容器引擎

固定对照 mobilecli@03be42d41fb8173203498222f24325073fcdf04a 的 list/pull/push/mkdir/remove。当前仅实现有界 list/read 原生基础；公共 SDK/CLI/MCP、桌面、分发和写入/建目录/删除均未因此通过。

Go1.27.1 标准库 os.OpenRoot 为描述符级边界。根身份由平台独立解析，再以 UID/device/inode 校验已打开根；容器更换拒绝。请求只允许规范相对路径，普通文件读以 O_NONBLOCK 打开后检查类型，拒绝 FIFO/目录/特殊文件，限制字节和列表条目及 JSON 大小。内部相对软链可读取，逃逸和绝对软链拒绝；Root 本身不禁止挂载或设备文件。结果 atomic:false，listingComplete 仅描述此次枚举未被上限截断，不能证明并发场景下文件不存在。

协议以严格 canonical base64 JSON argv 传入，不依赖 exec-out stdin/EOF 或 HDC 对原始 JSON 的引用。stdout 两帧：owner/token/PID/UID，再结果或结构化错误；没有 stderr 私有路径诊断。Android 的 exec-out 会合并 stderr 且错误可能返回 code0，必须验证协议内容。

最终原生 race 9/9、go vet、探针 Node 语法和 diff 检查通过。1000 次并发子路径软链替换：32 次容器内读取、968 次拒绝、0 次容器外读取。测试覆盖二进制/空文件、条目和字节边界、软链/FIFO、根重命名替换、严格输入和根身份。源文件及最终构建 SHA256、报告 SHA256 见 `work/vela-enterprise-goal/app-files/reviewed-native-source.json`；日志已从 /tmp 保存至该证据目录。

## 实际模拟器基础探针

最终报告均 passed/closed=true、cleanupErrors=[]：

- Android `android-cache-native-1790792869232/report.json`：emulator-5560 当前 user0；现有 Compose Demo dev.vela.demo.compose 可 debug，UID10195。准确语法 run-as APP --user USER。shell 所有 /data/local/tmp helper 无法以 App 执行，采用明确的临时 code_cache 工具准备，hash 核对后运行；列表和工具前1024字节/hash吻合，结构化 traversal 拒绝，远端 PID 退出、精确非递归清理。dev.vela.demo 不可 debug 仍拒绝。没有写入真实 Bilibili 容器。产品读取不得隐式写入工具，后续需显式准备生命周期。
- iOS `ios-native-1790792869184/report.json`：C341D1E4-D9A3-4336-BBF0-891F2AE0D3F4 / dev.mtest.bridge.host；simctl get_app_container 的 data 根，经 bigint lstat UID/dev/inode 核对。受控 Library/Caches 夹具包含二进制、Unicode 和 shell 元字符文件名；截断/hash、逃逸/FIFO/traversal、前后同一容器4阶段通过，逐个 unlink/rmdir 清理。
- Harmony `harmony-native-1790792869185/report.json`：127.0.0.1:5555 / dev.vela.demo；官方 hdc shell -b 调试上下文和 mountinfo 共同确认 EL2 base，实际根 UID20020073，工具进程 UID2000。dataDir 仍为空，但官方调试目录和挂载证据提供已验证替代路径；未猜测全局 App 路径。根原有 mode777，无权限修改；工具和 Demo 缓存夹具按 hash 精确清理。EL1/数据库/其他数据区域未通过。HDC 官方源码获取因 DNS 失败，不能声称已检查其源码实现。

## 失败保留和下一步

保留 /data/local/tmp 执行拒绝、stdin 挂起、exec-out code0/合并 stderr 的探针误判、HDC JSON argv 失败的全部原始报告。stdin 挂起旧报告的 closed:true 已作废，独立 process-audit 确认其 PID11470 后来已不存在。预根身份/预字节边界的历史成功不能替代上述最终报告。

下一步为严格浏览器通用契约、主机/远端进程所有权、公共会话接口和三平台适配，再验证桌面、独立安装消费者、Mac 资产及字节对应。正在运行的消费者/验收期间不重建其 dist、原生资产或包。持续日志、长耐久/故障矩阵、同条件上游 P95、App 管理以及真实广告 Mock/网络/曝光/点击总门槛保持未完成；指定 Android USER-CA 授权和 iOS/Harmony Bilibili 模拟器应用仍缺。

## 后续共享接口与 iOS 模拟器源码验收

浏览器通用严格 AppFileRequest/AppFileResult、SDK session.files(request)、CLI files list/read、MCP device_files、Runtime 回执/去重/取消/关闭和 HostSessions/HTTP session.files 已接入同一契约。工作台 MCP vela_files 与 discover/run 方法边界亦已接入。请求只允许相对路径；未知字段、任意主机根、外来 App/设备/来源/范围、字节/base64/hash/条目和独立 JSON 上限不符均拒绝。操作只读，不隐式安装工具、不修改 UI。

当前公共适配仅支持 Apple Silicon macOS 的 iOS Simulator data 容器：simctl 明确解析根，bigint UID/dev/inode 前后核对，原生 fd 根 admission guard；工具 manifest/bytes/SHA256、两帧 token/UID/实际子进程 PID 均检查。每个外部容器探针和工具都由 Driver 持有 Unix 进程组。超时/取消等待收尾；若收尾未确认，统一 quiescence 检查阻断其他观察/操作/恢复及租约释放。最终父级复核发现的“仅阻断再次读文件”缺口已修复并复验。

最终证据在 work/vela-enterprise-goal/app-files：

- public-final-full-tests.log：完整配置 Node **584/584、零跳过，35.980s**。配置既有 proxy Python 和本地 KNTR context 前提。
- public-final-foundation-tests.log：文件专项 **11/11**；public-electron-node-tests.log：实际 Mac 包内嵌 Node 同项 **11/11**。覆盖进程与子进程结束、整体预算、回执、未确认收尾阻断、超时保留租约、关闭和断连取消。内嵌 Node 只是使用未变的 Mac 可执行文件加载隔离源码模块，不能算 Mac 包已包含文件能力。
- ios-public-1790797662693/report.json：最终真实 iOS Simulator/WDA 会话的 SDK/CLI/MCP、回执、输入拒绝、取消、100ms 整次预算及关闭 **8 阶段**，passed/closed=true、cleanupErrors=[]、UI 动作0、工具进程0。100ms 查询允许预算内完整验证或终止拒绝，不要求无故超时。
- desktop-source-1790797923806/report.json 与 browser-observations.json：真实源码面板/HTTP/HostSessions/iOS 文件查询 **7 项可见检查**。目录和2048字节/hash、失败清旧结果、显式重读、非法路径、真实缺失文件、延迟回复切换已结束现场后不回填。侧栏溢出修复后截图已视觉检查：panel client/scroll width 同为229，pre 同为205，最大高220。页面、服务和夹具正常关闭。
- public-device-build.log、public-backend-build.log、public-web-check.log、public-web-build.log：隔离 TS/网页检查与构建通过。reviewed-public-source.json：父级实际检查25文件及消费者，最终 UI 后 source hash 和原生 manifest/bytes 未变；diff 与新脚本语法检查通过。

失败均保留在 public-harness-audit.json 及原始日志：隔离环境缺资源/3跳过、混用 canonical/shadow 依赖导致 instanceof class identity 失配均不计通过。完整回归还发现一个原有队列测试假设：同毫秒任务按时间/ID 排序，不保证 case-0 先启动。仅修正测试为释放实际先启动者并确认两任务串行，生产排序未改。前置 hash 与失败日志均保存。

### 未通过的产品和分发边界

既有 MCP 消费者使用的 canonical dist/资产未重建。**当前 Mac 包及基础 tgz 仍是前一轮日志版本，不含本次文件接口/资产。** staging、构建 hook、包验证、独立安装消费者/strict 类型、实际 Mac 包文件面板均未通过。

源码 UI 使用明确的 Demo 展示夹具；私有 loopback 网关只增加 Demo 项目并为其返回 null 的 Android debug/Mock 元数据，所有文件请求转发真实服务，文件结果未 mock。生产 Bilibili 准入仍拒绝 Demo，真实 iOS 手动工作台入口/无网络元数据路径仍未验收。首轮普通 session 作为 debug 展示导致的失败保留；不因此放宽产品准入。IAB 下载事件等待30s超时，**下载字节/文件名未验收**。Playwright CLI 因 npm 镜像 DNS 失败，未修改网络设置，改用已有 CUA/IAB 检查源码界面。

Android/Harmony 公共适配与远端归属/停止仍未实现，不能把三平台原生探针当作三平台公共接口通过。Android 显式工具准备、Harmony 官方 EL2 根/mount 验证、上游 push/mkdir/remove/完整 pull、持续 tail、App 管理、耐久/故障矩阵、同条件 P95、完整真实广告链继续未完成。


## Android 显式工具生命周期与最终公共源码验收

本节是当前文件源码状态。新增 `AndroidAppFiles`、SDK `prepareFiles/releaseFiles`、CLI `files prepare/release` 和 MCP `device_files_prepare/device_files_release`，都走同一 DeviceRuntime 回执路径。读取仍是 `device_files` 的严格嵌套 request；不会隐式安装工具。Android 当前仅明确模拟器，使用当前用户 `run-as` 与其真实 App 根，验证 root/cache/tool directory/helper/gate 的 UID/device/inode，并在已核对的 cwd 中暂存/调用/清理。只显式准备唯一 code_cache 工具目录和 adb 临时工具文件，不修改用户文件。

原生 gate 使用独立 token 和普通文件 inode；要求当前 UID、0600、单一硬链接，拒绝软链/替换/异常状态。读取持有共享 flock 直到内核进程退出；正常完整响应后用排他 drain 保留准备，取消/超时/未确认启动使用排他 revoke。撤销是单向状态；即使原 adb 调用尚未收到 owner 帧、远端以后才启动，也只能拒绝读取。主机 adb 退出、单次 PID 不存在或原生自截止本身不作为远端收尾证明。启动截止在第一帧输出前建立。

远端准备前写入严格、本地有界的所有权记录，原子替换前刷盘文件并刷盘记录目录；reading/revoking/cleanup 状态同样持久化。没有确认完整准备的 intent 不自动按文件不存在来清理或释放设备，需要检查原始记录。已确认 gate 的旧进程记录可先撤销再按精确身份清理。其他存活 owner 不被接管。文件释放始终可达，但不清除先前未知 UI 操作的恢复要求；Runtime 和 HostSessions 在新会话启动及后续操作前核对未结束资源。整次预算在最终记录落盘后再次检查；资源确认收尾可能晚于读取预算。

最终检查（输出冻结后执行，没有运行期间重建）：

- 完整配置 Node 584/584，零跳过，35.392s：`gate-validation/public-full-tests.log`。
- 文件专项 15/15，零跳过：`gate-validation/public-foundation-final.log`。覆盖 gate 帧身份、未知准备在 owner 退出后仍阻断且不发远端猜测命令、严格 CLI、释放可达而恢复状态保持，以及原文件边界/取消/租约检查。
- 原有 Mac 可执行文件内嵌 Node 运行新源码模块 15/15：`gate-validation/electron-foundation-final.log`。这是运行时兼容性检查，不能当新能力已经打包。
- Go race 通过：12 个行为测试加一个仅供子进程夹具使用的测试入口；6 个拒绝边界子例通过。1000 次软链替换为 21 次容器内读取、979 次拒绝、0 次容器外读。`gate-validation/go-race-reviewed.log`；go vet、device/backend/web TS、脚本语法与 diff 检查通过。
- Android 原生 gate 7 阶段：`android-gate-1790802102545/report.json`。实际远端 flock 等待、正常重复读取、已派发但未收到 owner 帧的延迟启动在撤销后拒绝、精确清理通过。
- Android 公共 SDK/CLI/MCP 10 阶段：`android-public-1790802209434/report.json`。实际捕获正在持锁等待的远端 native 进程，取消和会话关闭先确认撤销/清理；未准备与不可 debug Demo 均拒绝。UI actions=0，ownedNativeProcessesAfterClose=0，临时工具与 journal 清理通过。
- iOS 实际 WDA + SDK/CLI/MCP 回归 8 阶段：`ios-public-1790802102573/report.json`。实际新原生 helper 的二进制/hash、回执复用、取消/关闭通过。
- Harmony 新原生 helper 4 阶段回归：`harmony-native-1790802102514/report.json`。官方 EL2 context/root、普通二进制限额、结构化错误与清理通过；仍不是 Harmony 公共 ownership 适配通过。

所有最终实际报告 passed/closed=true、cleanupErrors=[]。最终源文件、原生 manifest/完整二进制、回归报告和日志的 hash 及主线程复核见 `gate-validation/reviewed-android-source.json`。复核覆盖真实最终源和 Runtime/Driver/SDK/CLI/MCP/HostSessions 上下游，修正了启动 timer 顺序、记录刷盘和最后一次预算核对；上述最终验收均在修正后进行。

失败报告原样保留：3 次 Android gate 夹具把 exec-out 合并的 `flock: Bad file descriptor` 误认为持锁就绪；修正为明确 fd 传递 `3<&3` 和精确 locked 标记后，fdinfo 及实际排他等待才成立。另一次公共取消夹具没有匹配实际 native 进程，改用 Toybox 官方 `ps -w` 和精确 NAME 后重验。中途测试代码编译失败亦保留。详情 `gate-validation/failure-audit.json`；所有原失败报告都是 failed，不重标为成功，收尾均已确认。

剩余完整门槛未缩减：Harmony 公共生命周期、完整 pull/push/mkdir/remove、native staging/package inventory、独立新包类型/消费者、实际 Mac 文件面板与下载字节/文件名、Android 人用桌面准备入口、真实 iOS 手动工作台入口、持续日志、App 管理、长耐久与完整进程/断连/断电故障矩阵、相同条件上游 P95、真实 Bilibili 广告 Mock/网络/曝光/点击链。未知准备当前明确保留并阻断，尚无通用自动恢复；没有断电验收。Android x86_64 原生仅交叉构建，实际 Android 验收为 arm64 当前 user0。指定 USER CA 授权及 iOS/Harmony Bilibili 模拟器 App 仍缺。

canonical dist/资产、Mac 和 tgz 没有重建，仍是日志版本；本节新文件能力只验收隔离源码输出。原桌面 iOS 展示夹具及下载超时的限制保持，不因本轮 Node 或 SDK 通过而变成桌面/分发或 Bilibili 业务通过。完整目标保持 ACTIVE。

## Harmony 公共生命周期与源码桌面准备／释放

本节更新当前源码状态；早期 Android/iOS 报告保留为历史证据。Current Codex 直接实现及主线程复核，没有委派实现。新增 HarmonyAppFiles，并共用原生资产 manifest/普通文件/完整字节/SHA256 校验；Android ABI 选择与 iOS simctl 容器/PID/描述符边界保持原语义。Harmony 仅接纳明确本机 ARM64 模拟器和官方 `hdc shell -b APP` debug 视图。核对 bundle/App UID、官方 cwd、sharefs source 与 ext4 EL2 lower bind；sharefs 的 stat device=0 是实际描述符身份，不替换为下层设备号。debugtmp 只用于挂载佐证，不作为读取回退路径；不依赖 App PID，不猜 dataDir，不改权限。

显式 prepare 将已验证 ELF 和 gate 暂存到唯一 shell-owned `/data/local/tmp` 子目录，准备结果必须含 `source:harmony-debug-bundle`、`temporaryScope:device-staging`。该 temporaryDirectory 相对于设备暂存根，不是 App 根。读取仍仅覆盖所选 App 的官方 EL2 base。工具/root/gate 身份分别核对；持久准备/读取/撤销/清理 intent、真实原生 drain/revoke、未知准备保留阻断与精确非递归删除沿用统一契约。主机进程退出不替代远端撤销证明。

HostSessions 与 HTTP 新增 `session.files.prepare/release`，工作台 MCP 新增 `vela_files_prepare/release`，仅 discover/run 阶段有权使用；`vela_files` 标注 readonly。准备遵守普通 observation/quiescence/ownership 与恢复要求；释放保留 busy/finalizing/cancel/batch 所有权边界，可绕过文件 quiescence 拒绝进行清理，不能清除先前其他未确认操作的 recoveryRequired。生命周期意图/结果/错误都有事件；调用后无法确认的变更标为 unknown，不按错误文案猜测未派发。

源码面板覆盖三平台模拟器，Android/Harmony 显式准备／释放。准备前不能读取；请求处理中阻止重复操作；失败或 scope 变化清空旧数据；文件状态不明时禁用读取和重新准备，保留空闲时的清理入口。没有自动安装工具。

当前证据在 `work/vela-enterprise-goal/app-files/harmony-public-validation`：

- `full-tests.log`：完整配置 Node **587/587，零跳过，35.585s**。
- `foundation-final.log` 与 `electron-foundation-reviewed.log`：各 **18/18**，包括 Harmony sharefs dev0、外来目录/UID/挂载拒绝、dead owner 未知准备保持、有效但外来生命周期结果拒绝。后者用未改变的旧 Mac 可执行文件内嵌 Node 加载隔离新源码，仍不算新能力已打包。
- `desktop-lifecycle-tests-reviewed.log`：**6/6**，真实 HTTP 分发、主机身份/变更串行、清理可达、恢复状态保持、任务 MCP 目录及服务端权限。MCP 子进程从当前受测编译目录启动，不混用旧 canonical CLI。
- `public-final.log` 指向最终 Harmony SDK/CLI/MCP 模拟器报告；实际设备租约 contender 拒绝、未准备拒绝、显式准备、Unicode/shell 字面路径及1024字节/hash、回执复用、CLI/MCP、真实门锁等待中的 native 取消/关闭、临时工具/journal 清理、后继租约和夹具精确清理通过。UI actions=0、ownedNativeProcessesAfterClose=0。报告 `specialFixtureRefusals` 明确记录官方 sharefs 禁止创建 FIFO/软链；不能据此声称 Harmony native 特殊文件读取已验收。
- 共享资产回归：`android-public-1790805773272/report.json` **10 阶段**；`ios-public-1790805773272/report.json` **8 阶段**。二者 passed/closed=true、cleanupErrors=[]，真实当前 arm64 Android / WDA iOS 会话，取消/关闭/清理通过。
- `harmony-desktop-1790805473996/report.json` 与 `ui-acceptance.json`：实际隔离源码页面/HTTP/HostSessions/Harmony Demo，准备、目录、512字节/hash、处理中阻止重复、受控响应交付不明时清旧结果并保留释放入口、显式释放通过；passed/closed=true、cleanupErrors=[]、UI device actions=0。截图 `file-read.jpg` 和 `cleanup-reachable.jpg`。这仍是明确的私有 Demo 项目/工作展示网关，Android debug/network metadata 以 null 展示；不是 Bilibili 或真实无网络手动工作区准入通过。
- device/backend/web TS、隔离 Vite、脚本语法和 diff 检查通过。原生 Go 源和冻结三个 native targets 未变，当前完整 SHA 与最终报告/log/hash 见 `reviewed-harmony-source.json`。未改原生 Go 不重复把历史 race 当本轮新测试。

失败均原样保留：首轮夹具错误地要求新建 sharefs 目录显示 shell UID，实际是 App UID；该轮失败且原 closed 声明不完整，独立 `fixture-cleanup-audit.json` 用真实租约及确切 inode 确认残留空目录清理。第二轮 mkfifo 被官方 sharefs 拒绝，失败保留并成功清理；后续只记录这一实际平台排除，不访问下层路径绕过权限。中途新增测试导入未公开错误类型/unknown event data 编译失败、Harmony fixture 漏填项目平台的测试失败也保留，修正后重新运行。详情 `failure-audit.json`。

下载点击再次没有得到 IAB download 事件（5s 超时）；导出字节和文件名仍未验收。canonical dist/资产、Mac/tgz 未重建，仍是日志版；本轮是源码和模拟器基础能力验收。完整目标保持 ACTIVE，完整 pull/push/mkdir/remove、分发/独立消费者/实际 Mac 文件面板与下载、Android 实际手动入口、iOS/Harmony Bilibili workspace、持续 tail/App 管理/耐久/故障/断电/同条件上游 P95 和真实广告链门槛均保留。未知准备尚无通用恢复；Android x86_64 没有实际验证。指定 USER CA 授权与 iOS/Harmony Bilibili 模拟器 App 仍缺。Mac 开盖唤醒已获确认，不重复询问。

## 文件分发、独立消费者与真实 Mac 文件界面验收

本节更新分发状态；此前源码验收和失败报告均保留。当前 Codex 直接实现并主线程复核，main@714da0703fffb76b58dea3bf2af9c0d5b791d8ea，未提交或推送，既有 dirty/staging 保留。所有构建只在 `work/vela-enterprise-goal/app-files/distribution-validation/build-root`，未改 canonical dist/资产或 Applications。构建／重打包均在对应消费者退出后执行。

普通 device build 现在同时构建三个 Go1.27.1 原生文件 helper。staging 要求 protocol/gateProtocol=1、精确源文件 provenance、darwin-arm64/linux-arm64/linux-amd64 三目标、普通非软链可执行文件、Mach-O/ELF64LE ABI 及完整字节/hash，拒绝旧 gate、缺目标、额外文件或过期源；沿用原 transactional replacement/rollback。Mac extraResources 包含 app-files。修复公开 webview.d.ts 对全局 Buffer 的隐式依赖，改为源文件显式 type import，不改运行行为。TypeScript7 消费者显式启用已安装的 Node types，独立安装编译器，strict=true、skipLibCheck=false。

最终分发证据目录为 `distribution-validation`：

- 完整回归 `full-tests-reviewed.log`：**587/587、零跳过、35.730s**；staging `staging-first.log`：**15/15**，包括坏来源/目标/hash/ABI/模式/额外文件/软链、失败替换与失败回滚的资产保留。
- 最终 npm `build-root/outputs/foundation-packages`，本地 tgz，未发布。`independent-final-reviewed/report.json`：**6组通过**；全新 offline 无 workspace links、严格公共 exports/私有入口拒绝、三目标资产、实际安装的 Darwin helper 二进制字节/hash、CLI/MCP目录/显式生命周期，以及独立严格类型消费者。关闭校验取实际所属 daemon PID、确认 shutdown.sessionsClosed 并等待同一 PID ESRCH。
- 最终 Mac：`mac-reviewed/mac-arm64/Vela.app`，未签名，未替换 Applications；`mac-package-reviewed.json` **8组通过**，实际 package imports/Go worker/TLS失败归档及完整 native inventory/provenance，非只看构建退出码。
- 实际独立 npm 消费者：Android `android-public-1790807759207` **10阶段**，iOS/WDA `ios-public-1790807759206` **8阶段**，Harmony `harmony-public-1790807759206` **13阶段**。实际 Mac 内嵌 Node＋asar 模块＋外置 native root：`android-public-1790808129915` **10阶段**、`ios-public-1790808129915` **8阶段**、`harmony-public-1790808129915` **13阶段**。确认真实 shared lease、二进制/hash/CLI/MCP、实际原生锁等待中的取消/关闭、journal/工具/夹具精确清理；全部 passed/closed=true、cleanupErrors=[]、device UI actions=0。Harmony FIFO/软链依然是官方 sharefs 拒绝创建后的验收排除项。
- 实际 Mac GUI：`mac-ui-first/report.json` **7阶段**，真实 iOS Demo binary 2048字节完整下载、131073字节文件的65536字节截断下载；Electron native will-download 的 filename、保存路径、received bytes 和真实落盘 bytes/SHA 全部核对。无效路径清旧结果且不发 HTTP、实际读取后的受控交付失败、晚到前一现场结果不污染归档现场通过。实际 App PID 退出、backend关闭、夹具 inode/hash 后精确删除确认。
- `mac-ui-android-first/report.json` 和 `mac-ui-harmony-first/report.json` 各 **6阶段**；真实界面显式 prepare/list/read/download/release，已准备而响应被受控丢失时禁用读取/重准备、释放入口可达，释放确认后可重新准备。普通 App close 清理最后仍准备的工具，后继真实设备租约可接纳、journal为空、pageErrors/cleanupErrors=[]。Harmony 复制的唯一 Demo cache fixture 按 UID/device/inode 精确移除。截图 `file-read-download.png`、`unknown-cleanup-reachable.png` 已主线程检查。
- UI 与三平台实际设备测试使用 `mac-clean` 和 `independent-reviewed`。文档更新后生成最终包，`artifact-equivalence.json` 逐项核对 **6789个 asar文件**，Mac executable/Info.plist/asar/network worker/native inventory 全部与已实际测试的包字节相同；最终 npm device **355文件**仅 README 改变、wright22/cli3文件完全相同。最终8组 Mac运行和6组 npm消费者检查另行实际执行，不将字节相同关系写成在最终路径重新操作设备的报告。

原生 Go 六个文件未改；镜像重构建的原生二进制不是历史 gate-validation 二进制的字节复制。`go version -m` 显示历史 Git checkout 包含 vcs.revision/time/modified，非 Git 镜像不包含这些 build stamps；双方源文件hash一致。新三个目标以本次构建 manifest/inventory/hash及实际执行验收为准，不混用历史 helper SHA，也不把历史 Go race 标为本轮重新运行。

失败全部保留：初始完整测试因镜像漏 services/example/codec 输入失败（仅补镜像）；独立 helper 两轮参数顺序及行分隔夹具失败；严格声明先暴露 Buffer 全局缺失，再暴露 TS7未启用 Node types；中间 Mac 包实际缺 @nodable/entities，按锁文件在镜像重新安装真实依赖后重打包；三平台包内 MCP 因其默认环境过滤 ELECTRON_RUN_AS_NODE 超时，验收 harness 显式传该运行参数后通过。审计首次误以为 dependency README 会进 asar，实际零差异，修正为要求完整字节相同；另一次审计误要求 dependency d.ts 进入 Electron，修正为比对全部 runtime JS，声明完整性由独立 npm 严格消费者验收。失败报告不重标成功。

主线程最终源／上游下游与分发审计、全部 artifact/report/hash 在 `reviewed-distribution.json`，失败索引在 `failure-audit.json`。Demo项目/manual work及null网络元数据仍是明确私有展示夹具；真实 HTTP/HostSessions 文件结果与落盘下载未mock，不等于 Bilibili业务或真实 iOS/Harmony手动工作区准入。

完整目标继续 ACTIVE：完整pull/push/mkdir/remove、持续tail、App管理、耐久/完整进程与断连/断电故障矩阵、通用未知准备恢复、同条件上游P95、真实Bilibili广告Mock/网络/曝光/点击链均未完成。当前Android实际文件验收为arm64 user0，x86_64仅构建；指定USER CA授权和iOS/Harmony Bilibili模拟器App仍缺。Mac开盖唤醒已确认，不重复询问。无Pi/新代理/物理设备/信任修改/外部状态修改/部署。


## 2026-09-30 原生 mkdir/remove 基础与相对资产路径修复

当前 Codex 直接实现并主线程复核最终源码/phase diff、协议及上下游；main@714da0703fffb76b58dea3bf2af9c0d5b791d8ea，既有 dirty/staging 保留。原生 mkdir/remove 使用 descriptor-root、显式 parents/recursive、0700目录、禁止根/遍历、严格重复/大小写/跨操作字段及无损Unicode路径。根身份确认后才发独立 dispatched 帧；之后 syscall 失败保留 MUTATION_OUTCOME_UNKNOWN，可能部分递归修改，不冒充无派发。Mutation gate 排他锁不重新激活 revoked gate；完成只表示 syscall 返回，非 inode CAS、原子快照或断电持久性。

最终 uncached Go race 20个顶层入口（含一个子进程辅助入口）通过5.179s；vet、3目标native build通过。staging15/15零跳过5.816s、foundation18/18、iOS WDA12/12及隔离device build通过。实际Android/iOS/Harmony原生各6阶段passed/closed、cleanupErrors=[]、UI动作0、owned fixture精确清理与后继租约通过；只读SDK/CLI/MCP回归Android10/iOS8/Harmony13阶段均passed/closed且cleanupErrors=[]。所有验收所属进程经同一handle终态exit0确认，无相关native/测试/WDA进程遗留。不把此前full587说成本轮完整回归。

iOS assets允许相对输入，但原XCTest TestHostPath错误地保持相对；现于startWda生成配置边界path.resolve，实际同一相对资产输入通过。原始三平台首次失败保留：Android/Harmony harness错误地要求adb/hdc host退出码反映remote native拒绝；iOS WDA相对路径失败。首次Go重定向在测试启动前失败也保留说明。未读取/复制临时认证token。

审计及hash：app-files/mutation-validation/{reviewed-mutations.json,source-review.diff,failure-audit.json}，最终三平台android-reviewed/ios-reviewed/harmony-reviewed。manifest mutationProtocol1及精确mutations.go来源进入构建/staging；canonical生成资产、Mac/npm未重建，仍为此前已验收只读文件分发。公共schema/SDK/CLI/MCP/HTTP/UI仍仅list/read，未开放mkdir/remove；没有公开修改或durable mutation journal验收。原生探针只对自有随机Demo cache夹具执行，不算Bilibili业务通过。

完整目标ACTIVE：继续完整bounded-memory pull/push与显式公开mkdir/remove、持久transfer/temp身份/取消/未知结果/不重放、SDK/CLI/MCP/HTTP/桌面/独立包实际验收、持续日志/App管理/耐久故障断电/同条件上游P95及真实Bilibili广告Mock网络曝光点击链。公开remove须保护正在使用的tool/gate及祖先，不能沿用探针仅避开的路径。Androidx86_64实际验收、USER CA授权及iOS/Harmony Bilibili模拟器App仍缺。Mac开盖唤醒确认保留；无Pi/新代理/Git交付/物理设备/信任改动/部署/Applications替换。


## 2026-09-30 完整 pull 原生流式基础最终验收

当前 Codex 直接实现并主线程复核22个最终源码/消费者、phase diff、固定mobilecli@03be42d41fb8173203498222f24325073fcdf04a与实际报告/hash；完整目标ACTIVE。原生pull只打开selected-App descriptor-root普通文件，固定64KiB分块、十进制字符串offset/size避免JS整数损失、EOF后terminal字节/hash与明确completed/truncated:false。输出短写/失败、中断、超时均不产生成功完成；不整文件缓冲、不设置整文件大小上限、不静默截断。Root/gate held到进程退出，读取FD不随路径替换改变。changedDuringRead只依据size/mtime/实际字节量，false不能证明无并发变化或原子快照。

完整pull使用显式100–600000ms native传输预算；read/list/mkdir/remove仍100–10000ms，无默认扩张、自动重试或错误回退。本轮固定native60s/host65s。新transferProtocol1、transfers.go精确来源进入build/staging；所有重建仅隔离native-reviewed/stage-reviewed，没有重建活跃消费者的资产或canonical输出。

最终uncachedGo race27个顶层入口（含辅助子进程入口）通过10.311s，包含32MiB稀疏文件、固定frame界限、完整二进制/空文件、shortwrite/断管、替换根/软链逃逸、并发截断、FIFO拒绝、真实stdout背压deadline、取消等待排他gate与drain。vet、三个目标native build通过；staging15/15零跳过、foundation18/18零跳过、脚本语法/diff通过。不将历史full587说成本轮whole-suite重跑。

实际Android/iOS/Harmony均6阶段passed/closed=true、cleanupErrors=[]、UI动作0。Android12321408字节/189chunks约1.783s；iOS12281096字节/188chunks约0.296s；Harmony12321408字节/189chunks约44.430s。私有流式验收接收器将chunk依次写入自有0600 .part，最大pending152754字节，确认最终回执/EOF/退出/disk hash后才改名为下载结果；独立重新流式计算落盘bytes/SHA匹配。空文件完成，实际取消首64KiB后无terminal/无发布partial file、.part移除，远端drain确认；夹具inode核对清理、prepare工具/journal精确清理、主机进程退出、后继shared lease可接纳。全部所属handle终态exit0确认，未留下相关验收/WDA/native进程。

Harmony首轮原12MiB条件在host15s预算被SIGKILL，仅收到4194304字节，仍failed并closed/cleanupErrors=[]；原native10s timer是否触发没有直接证据，保持不确定。独立1倍helper诊断3080352字节实测11.323s；最终恢复原4倍helper要求并在明确传输预算下完成12.32MB，不用小夹具替代最终验收。HDC源获取因github.com DNS失败，未修改工具/声称其内部根因；保留documented HDC3.2.0d真实约0.27MB/s限制，不称性能对等。

审计：app-files/transfer-validation/{reviewed-pull.json,source-review.diff,failure-audit.json}；最终android-reviewed/ios-reviewed/harmony-reviewed/report.json及native-reviewed、stage-reviewed/assets manifest/inventory/三目标全部字节/hash核对。原生mkdir/remove冻结历史验收仍在mutation-validation；本次新native含pull并复跑全部Go行为，但公共schema/SDK/CLI/MCP/HTTP/UI仍list/read、未开放完整pull或mutation。已复核实际使用的隔离Device TS来源与canonical22源文件消费者中的10个readonly来源相同，未把旧compiled包称新公开API实现。

这只是私有native与接收器验收，不是production durable transfer journal、public destination publication/recovery、独立npm或实际Mac公开完整传输通过；Demo夹具不是Bilibili业务通过。canonical/dist/assets/Mac/npm保持先前只读文件分发版本，未提交/推送/部署/替换Applications。

下一步须完整push：显式目标创建/替换语义、descriptor-root目标与源/temp持久身份、流式hash、临时写入/commit边界、取消和未知结果不重放；随后统一公开pull/push/mkdir/remove契约与driver/runtime/SDK/CLI/MCP/HTTP/手动桌面，保护active tool/gate/祖先，持久intent/receipt/不确定状态/cleanup可达，三平台与独立消费者/真实Mac再次验收。继续continuous tail、App管理、长耐久/完整进程断连断电矩阵、未知prepare通用恢复/同条件上游P95及真实Bilibili广告Mock网络曝光点击链。Androidx86_64实际验收、指定USER CA授权和iOS/Harmony Bilibili模拟器App仍未完成；Mac开盖唤醒确认保留，无Pi/新代理/物理设备/信任改动/外部写入。


## 2026-09-30 完整 push 原生基础、显式发布模式与最终验收

当前 Codex 直接实现并主线程复核27个最终来源/消费者、phase diff、平台ABI及实际报告；main@714da0703fffb76b58dea3bf2af9c0d5b791d8ea，既有dirty/staging保留。完整目标ACTIVE。

私有native push从已显式暂存的selected-App-relative普通source读取，要求canonical decimal bytes/SHA256、随机transferId、create/replace与atomic/direct publication；无默认publication。Root/source/父目录/目标/旧artifact及目录sync能力确认后才dispatch。固定64KiB复制/hash到独占0600 sibling temp，source size/mtime/bytes/hash核对、file/directory sync、持久journal记录intent/writing/staged/committing/publishing/committed与root/parent/source/temp/journal/target inode身份。派发后任何错误仍unknown；保留artifact/journal，不自动清理或重放。完成journal仍保留，explicit ack/cleanup/recovery尚未实现；journal就地更新被中断可损坏，须保留不确定性。sync调用成功不是物理断电持久性证明。

atomic create：Darwin descriptor-root Link只在目标缺失时发布，随后确认/移除自有temp；Linux admitted directory FD上的renameat2 NOREPLACE，316/arm64常量依据Go1.27.1平台ABI核对，无弱化fallback。atomic replace用Root.Rename交换路径绑定，非inode CAS/immutable snapshot。direct必须在请求中明确选定：create用O_EXCL；replace打开并核对已准入的普通目标FD后才truncate，保留同一inode；publishing/targetIdentity日志先于复制，返回namespaceAtomic:false，处理中或失败可见部分目标。没有从失败atomic请求自动切换direct。SHA描述复制的字节，不承诺同UID App并发修改后的目标不变。

实际Harmony的atomic create和Root.Rename replace都在commit阶段返回EACCES13（harmony-diagnostic与harmony-replace-diagnostic），不是猜测；staging字节/hash/sync此前已通过。具体filesystem/security根因未证实，不修改权限/信任/privilege，不绕过官方debug EL2路径。保留atomic未通过这一能力限制。最终Harmony以全新fixture/transferID和命令行明确--publication direct独立验收，不把direct称atomic通过。

最终uncachedGo race39个顶层入口（含辅助子进程入口）通过11.912s，vet/3-target build、staging15/15零跳过7.222s、foundation18/18零跳过2.598s、脚本语法/diff通过。覆盖32MiB完整复制且native working allocation<2MiB、空/二进制、明确模式/无损路径、source/hash变化、pre-admission拒绝、输出短写/丢失、commit竞争不覆盖、外链/root replacement隔离、实际helper强杀后writing journal/temp身份、直接发布的partial target与旧binding变化保护。不是wholeNode587重跑；本机原生强杀不是Linux模拟器publication强杀/断电矩阵通过。

实际Android/iOS/Harmony均7阶段passed/closed=true、cleanupErrors=[]、UI动作0、source>12MiB、创建/空替换/完整替换3次完成且真实disk bytes/hash匹配，existing create/missing replace/same transfer replay三次predispatch拒绝，错误hash一次dispatched unknown，原目标保留且owned temp/writing journal可读。Android/iOS选择atomic；Harmony选择direct并验证替换保留inode、namespaceAtomic:false。journal经真实共享SDK只读files读取核对；直接native probe不冒充SDK修改回执。工具/fixture inode核对后显式清理、remote gate drain、所有主机进程终态exit0、后继设备租约可接纳。没有活跃验收/WDA/native进程遗留；不重启模拟器。

证据目录app-files/push-validation：reviewed-push.json（27源hash/manifest/3报告/日志）、source-review.diff、failure-audit.json、native-publication、stage-publication与android-publication/ios-publication/harmony-publication。manifest pushProtocol1包含精确5个push源码和3目标；manifest/所有native与完整staged inventory字节/hash核对。首次Harmony失败、带errno诊断失败、replace诊断失败全部保留closed/cleanupErrors[]；最初错误cwd的gofmt与外部x/sys查询DNS失败也记录。未安装新Go依赖。

公共schema/SDK/CLI/MCP/HTTP/UI仍list/read、readonly hints准确；这只证明native从预先暂存App-relative文件复制，尚无完整host-to-device上传/持久source staging/公开transfer journal与ACK/恢复/取消交付契约。canonical输出、Mac/npm未重建，仍是此前已验收只读文件版本；未提交/发布/部署/替换Applications。Demo不是Bilibili业务。

下一阶段须把完整pull/push/mkdir/remove接入统一公开契约和实际桌面：host/remote transfer/temp身份、source staging、不确定结果不重放、ack/cleanup与清理可达、active tool/gate/祖先保护、预算/remote drain/关闭租约、CLI/MCP mutable hints、HTTP/manual UI明确publication能力与partial风险、3平台/独立包/实际Mac验收。Harmony atomic publication限制不得抹去。完整日志tail、App管理、长耐久/完整进程断连断电矩阵、未知prepare通用恢复、同条件upstreamP95、真实Bilibili广告Mock/网络/曝光/点击仍未完成；Androidx86_64实际验证、指定USER CA授权及iOS/Harmony Bilibili模拟器App仍缺。Mac开盖唤醒确认保留，无Pi/新代理/物理设备/信任改动/外部写入。


## 2026-09-30 公开修改接口前置：工具保护、持久回执与进程终止修复

完整目标保持 ACTIVE；当前 Codex 直接实现并复核最终 13 个阶段源码/差异、native gate/root、三平台 adapter/Driver/Runtime/SDK/CLI/MCP 消费链、固定上游 mobilecli@03be42d41fb8173203498222f24325073fcdf04a 的 android_fs.go/simulator_fs.go，以及真实报告。main@714da0703fffb76b58dea3bf2af9c0d5b791d8ea，保留原 dirty 和空 staging，无提交/推送/部署、Pi/新代理、物理设备、CA/权限改动或 Applications 替换。

原生新增 protectionProtocol1 和 controller 私有 --protected-path/--protected-id（严格位于 gate 参数之后）；公开 JSON 不接受保护字段。保护 Android 活跃 code_cache 工具目录、祖先、后代和解析后的符号链接/文件硬链别名。保护路径祖先必须是与准入身份匹配的普通目录；递归删除使用 descriptor 子目录、128-entry 分页与逐项 inode 检查，预检拒绝先于 dispatch，运行阶段再次核对并确认工具身份。跨子目录 ../ 别名必须从完整 selected-App root 解析，再与删除描述符条目身份匹配。允许普通 sibling 和 App 内 sibling alias，外部/悬空软链仅 unlink，保持 parents/recursive 显式语义；无同 UID 对抗性 inode CAS/原子快照保证。旧私有无保护探针仍可用，公开 adapter 必须要求新 manifest 能力后才允许修改。

新增内部 app-file-mutations.ts：mkdir/remove 独立严格 schema、mutationId、显式 parents/recursive 与 100–10000ms timeout；回执绑定 owner/UID、可知时本地主机 PID、operation/path/options。仅严格 native 两帧拒绝是 rejected；缺失/损坏/不匹配/dispatch 后失败一律 unknown，拒绝重复 JSON 键（含转义键），不把 AppFileCancelledError 的继承关系当成安全重放依据。新增内部 app-file-mutation-ledger.ts：私有普通单链接 0600、64KiB 有界读取、intent 在 launch 前写入/sync、终态临时文件 sync/rename/目录 sync，目录创建的父链也 sync。device/App/platform 隔离；请求 hash、原 root/helper/resource 绑定保存；同 mutationId 不重放，换请求拒绝；未完成 intent/unknown 阻止新修改，进程死亡/PID 缺失不会清除。显式 acceptUnknown acknowledgment 在资源 quiescence callback 成功后只增加 acknowledgedAt，原 intent/unknown 保留。损坏记录、临时残留、替换身份/权限拒绝。真实 host SIGKILL 验证 intent 留存；不是物理断电证明。

iOS 真实只读回归首次在 100ms tight budget 出现 kill EPERM 从 timer/EventTarget 回调逸出导致主机验收崩溃。EPERM 根因仍未证实。修复公共 AppFileProcessOwner：SIGTERM/SIGKILL 失败不从 callback 抛出，保留终止错误；EPERM liveness 按未确认活着保留 ownership，只有 exit/group drain 确认后才结束 capture。两个针对性错误注入测试验证无进程崩溃、探测不确定时阻止 handoff。原失败 stdout/旧 home 保留；旧 started receipt 经原 runtime 恢复为 unknown，不重放。仅在 App root、原 fixture path、完整 synthetic bytes/hash、当前 file/dir inode 确认后移除原自有夹具；原崩溃 probe 未预存 file/dir inode 的限制记录在 ios-crash-recovery.json。新的 iOS harness 在写入后预存 fixture inode 并核对清理。

最终 uncached Go race 45 个顶层入口（含 helper）通过 11.401s，vet、三个目标 native 编译、manifest 来源与所有 native bytes/hash 核对通过；独立 stage 全 246 文件重新核对，staging 15/15 无跳过。独立 TypeScript 编译通过；最终 Node 32/32 无跳过：readonly foundation18、ledger12、process-owner2，2.897s。语法检查、git diff --check、最终主线程复核通过。不把旧 whole Node587 当成本轮重跑。

真实私有 native：Android8阶段（包含 active tool/ancestor/descendant、跨 subtree 别名直接/递归删除 predispatch 拒绝、readonly 工具检查），iOS6、Harmony6；均 passed/closed、cleanupErrors=[]、普通创建/删除/unknown、确切清理与 successor lease 通过。最终源码的实际 readonly SDK/CLI/MCP 再验：Android10、iOS8、Harmony13阶段，均 passed/closed、cleanupErrors=[]、UI actions0。Android 首次私有 probe 的参数次序错误得到严格 INVALID_INVOCATION 两帧拒绝；原 failed/closed:false 报告不改写，SDK session 已 closed，修正后新 probe/后继租约通过。

证据：app-files/public-mutation-validation/{reviewed-foundations.json,source-review.diff,source-hashes.json,failure-audit.json,go-race.jsonl,staging.tap,final-node.tap,ios-crash-recovery.json,NEXT-INTEGRATION.md}，native-protection/stage-protection 与 Android/iOS/Harmony 报告。主线程复核通过的是上述私有原语/内部 ledger 和错误处理修复，未声称公开修改验收通过。

下一步在注册 files_mutate/files_pending/files_ack 前必须接好 native resource quiescence 的持久证明。Android/Harmony 现有 release/close 会删除 tool record，须在删除前持久保存与旧 resourceId/gate inode/token 绑定的 verified drain/revoke 证明，或保留可显式恢复的记录；不能从新 Driver 空进程集合、旧 PID 或 tool 缺失猜测已安全。iOS 目前只有 detached host process owner，公开修改前须新增持久本地 gate/resource intent，以便主机死亡和迟到 launch 后可验证 revoke。Ledger 的 callback 测试替身不等于三平台真实 drain 验收。

当前公共 schema/SDK/CLI/MCP/HTTP/UI 仍只有 list/read 与显式 tool 生命周期，readonly hints 维持准确。新 ledger/schema 还未接入公开操作；ack/release/pending 在 needs_recovery 的可达性、保留其他 recovery、recover 不清持久 unknown、平台 mutation/cancel/ack/cleanup/successor、HTTP/manual 请求去重和桌面 UI/package 尚未完成。随后继续完整 public pull/push/source/temp/publication/ack/recovery、独立 npm 与实际 Mac、日志 tail、App 管理、耐久/完整断连断电矩阵、同条件 upstream P95 和真实 Bilibili 广告 Mock/网络/曝光/点击链。canonical dist/assets/Mac/npm 未重建，仍为此前只读分发；Demo 不是 Bilibili 业务验收。Harmony atomic EACCES、Android x86_64 实际文件验证、指定 USER CA 授权、iOS/Harmony Bilibili 模拟器 App 等限制仍保留；Mac 开盖唤醒确认保留。


## 2026-09-30 SDK/CLI/MCP 公开 mkdir/remove 最终复核与验收

完整目标仍 ACTIVE，当前 Codex 直接实现并复核最终源代码、原生 gate/protection、持久 ledger/resource、三平台 adapter/Driver/Runtime 与 SDK/CLI/MCP 消费链及实际报告。main@714da0703fffb76b58dea3bf2af9c0d5b791d8ea；原 dirty/空 staging 保留。未使用 Pi/新代理，未提交推送、部署、操作物理设备、改 CA/权限或替换 Applications；canonical dist/assets 和其他 MCP 消费者未改动。

公开 files_mutate 使用严格独立 mkdir/remove 请求、mutation_[a-f0-9]{32}、显式 parents/recursive 和 100–10000ms 预算。相同 ID 不派发；改变请求拒绝；未解决 intent/unknown 阻止新修改。files_pending 只读，files_ack 需 acceptUnknown:true，保留原始 intent/unknown 和其他恢复错误。只有完整严格 native 两帧拒绝属于派发前拒绝；取消、缺失完成、根身份变化等均保守 unknown。原只读 files hint 保留，MCP 修改 destructiveHint:true。

Android/Harmony 删除工具前持久保存与原 device/App/platform/root/helper/resource/UID/gate inode/token 绑定的原生 revoked 回执，文件/目录 sync。新 Driver 空进程集合、旧 PID/工具缺失不能证明 quiescence。iOS 增加私有主机工具/gate 持久资源，不向 App 安装工具；preparing/ready barrier、helper/inode/hash、ledger intent 先于 launch、原生 revoke 后 cleanup。父级复核修复失败 pending/ack/release 清掉原恢复状态的问题，并补齐 iOS 资源目录父链 sync 和私有目录/记录校验。

最终针对检查 39/39、零跳过；包括真实 host SIGKILL ledger intent、EPERM ownership、真实本机 native revoke、iOS ready/running/revoking 持有者真实退出后的后继原生撤销、不重放与不确定 preparing 保留。整仓配置齐全 Node 587/587、零跳过，独立 TypeScript 与 Vite 通过；已有 Vite externalization/chunk-size warnings 保留；语法与 git diff --check 通过。本阶段未改 Go，之前 45-entry race/vet/三目标原生证据独立保留。

最终真实模拟器 SDK/CLI/MCP：Android 11、iOS 10、Harmony 10 阶段，均 passed/closed=true、cleanupErrors=[]、UI actions0。验证显式 mkdir、Unicode/元字符、重复 ID 无 native 调用、非递归非空删除 unknown、pending/ack/recovery 不重放、关闭/重连保留 unknown、真实 native owner/PID 在独占 gate 下等待后取消与撤销、递归删除自有夹具及后继 lease。Android 另证明活跃工具删除 PROTECTED_TOOL_PATH 派发前拒绝且工具仍可用。

失败记录不改写：固定 gate 持有时长/测试 Promise 错误、MCP 重复 close、ADB stdin release 不通、错误进程筛选、遗漏 assets 的恢复和隔离构建缺文件均记录并修正。初次 final-focused 36pass1fail 是 100ms 溢出夹具先触发启动超时；只把溢出夹具预算改 5000ms，独立短超时检查保留。初次 whole-node 8fail 全为隔离目录缺文件；修复后 584pass3skip，再完整环境 587pass0skip。

证据 app-files/public-mutation-integration/{reviewed-public-mutations.json,source-hashes.json,source-review.diff,failure-audit.json,final-focused-reviewed.tap,whole-node-configured-reviewed.tap,*-parent-final/report.json}。固定 upstream mobilecli@03be42d41fb8173203498222f24325073fcdf04a 的 android_fs.go/simulator_fs.go 再次核对：缓冲完整 pull/write、词法 simulator containment 与直接 mkdir/remove；未以这些弱点替换本地合同，也不宣称总体性能或企业级满分。

HTTP/HostSessions/桌面人用修改与独立 npm/实际 Mac 修改分发尚未验收；public 完整 pull/push 仍未实现。未准入 preparing 残留继续阻断；完整断连/进程死亡/断电矩阵、日志 tail、App 管理、长耐久、同条件 upstream P95 和真实 Bilibili 广告 Mock/网络/曝光/点击继续推进。Demo 不替代 Bilibili；Harmony atomic EACCES、Android x86_64 真实文件、指定 USER CA 授权与 iOS/Harmony Bilibili 模拟器 App 缺失保留。Mac 开盖唤醒确认保持有效。


## 2026-09-30 HTTP/桌面与独立发行包文件修改最终验收

完整目标仍 ACTIVE。当前 Codex 直接实现、检查最终差异与 ledger/resource/三平台 Driver/Runtime/SDK/CLI/MCP/HTTP/UI 消费链；无 Pi/新代理、Git 交付、部署、物理设备、CA/权限改动或 Applications 替换。main@714da0703fffb76b58dea3bf2af9c0d5b791d8ea，原 dirty/空 staging 保留。canonical dist/assets/node_modules 和无关 MCP 消费者未改变，全部构建与发行包位于隔离 mirror/stage。

新增只读 files_outcome / session.fileMutationOutcome / CLI files outcome / device_files_outcome，以及 HTTP session.files.outcome 和 workbench vela_files_outcome。pending 不包含已完成回执，不能恢复丢失的完成响应；单项查询按原 ID 读取同一私有绑定 ledger，没有原生派发。absence 仅是检查证据，绝不授权重放。HostSessions/HTTP 严格 mutation/pending/outcome/ack 在既有任务授权后解析；记录 intent 先于 Driver，校验 App/device/request，unknown 保留恢复状态，ack 保留原 intent/unknown 与其他 recovery。恢复旧工具只在取得设备租约后执行。主线程复核补修：租约获取失败时不调用 Driver.close，避免未持租约去认领/撤销残留工具；真实租约争用测试证明恢复与关闭仅在已取得租约期间执行。

桌面新增显式 mkdir/remove、parents/recursive、时间预算及删除确认；HTTP 之前 sessionStorage 保存完整单次请求，失败/重挂载/现场切换保留原 ID；原完成可只读查回，不再次派发。缓存恢复也还原操作、方式和预算。未知结果明确接受并确认原工具撤销，原结果仍未知，恢复获取新观察后还要主动“开始新的文件修改”。陈旧现场回包不填入新现场；read/download 与修改 busy 相互约束。

最终配置整仓 Node 593/593、零跳过；主线程修复后的 Host/lifecycle focused37/37、device7/7、CLI/help/host17/17 通过。未配置环境的590pass3skip报告保留，最终使用已有 pinned proxy Python 与只读 KNTR context593pass0skip。独立 device/Wright/root/web TypeScript、最终 root/web 与 Vite 通过；Vite 已有 externalization/chunk warnings 保留。独立离线安装3个 tgz，通过完整性、无 workspace links、public exports、native3目标、实际本机二进制读取、CLI/MCP 生命周期和 strict/skipLibCheck:false 声明；新增类型检查覆盖修改/lookup/pending/ack 与非法模式/不显式未知确认。源与安装包三平台 SDK/CLI/MCP lookup分别 Android12、iOS11、Harmony11 阶段，全部 passed/closed、cleanupErrors=[]、nativeCalls9/8/8、UI actions0。安装包 manifest published:false。

最终源码三平台 HTTP 各8阶段，真实 SDK/HTTP mkdir、Unicode/字面元字符、dedup/原 ID lookup、unknown/pending/ack/recover、跨 close 后继原撤销证明与自有夹具递归清理/lease。可见源码浏览器10阶段通过。实际最终 unsigned Mac bundle 对 Android/iOS/Harmony 修改各8阶段通过：丢失完成回包、原 ID 检查无再派发、持有完成回包后现场切换、重挂载、unknown 确认、显式 release/recover/prepare（Android/Harmony）、最终清理；实际 App 内 UI actions0、pageErrors=[]，owned fixtures 已清理、App 进程和后台已退出。控制回包失败与真实 Demo admission 产生的400 console日志保留，不称零 console errors。实际同包 readonly/download7阶段与2次下载也通过：完整2048字节和明确截断65536字节均精确匹配字节/SHA256，迟到读取不污染其他现场。

最终产物 app-files/desktop-mutation-integration/mac-build-reviewed/mac-arm64/Vela.app：533个运行文件、247个含 inventory 的 native文件逐项 size/hash/bytes 与已验收镜像一致，Go worker 精确一致。22个本阶段相关生产者/消费者源文件与编译镜像逐字节一致；31个源/测试/脚本哈希保存。Electron 默认不打包依赖 .d.ts；运行 JS 全量匹配与独立 npm 声明验收分开。首个 Mac包因链接镜像漏传递依赖 @nodable/entities 无法创建窗口，原 failed artifact/report 保留；复制 authoritative lock 后仅在 mirror 离线 npm ci --ignore-scripts，并复用已有 Electron dist 重打包。最终 missing-transitive runtime import 和真实 UI 均通过。另保留无 lock npm ci、UI harness scene/details 时序、初始 .d.ts inventory假设与此前 TS/错误cwd设置失败；不修改旧失败报告。

证据 app-files/desktop-mutation-integration/{reviewed-desktop-mutations.json,source-hashes.json,source-review.diff,mirror-source-match.json,failure-audit.json,whole-node-final-configured.tap,host-final-review.tap,installed-packages-final/report.json,*-installed/report.json,*-http-reviewed/report.json,mac-mutations-reviewed-2/report.json,mac-android-mutations/report.json,mac-harmony-mutations/report.json,mac-readonly-reviewed/report.json,mac-bytes-reviewed-2/report.json}。基线19个初始文件；command额外基线在最初lookup实现后采集，不能把该局部diff称完整lookup增量；前阶段原baseline/hash仍保留。

上述为模拟器 Demo 的文件基础能力与发行包验收，不是 Bilibili 业务通过或整体满分。public 完整 pull/push、持久 source/temp/transfer/publication/ack/recovery、未知 prepare 通用恢复、完整崩溃/断连/断电矩阵、continuous logs、App管理、长耐久/完整桌面业务、同条件 upstream P95 和真实哔哩哔哩广告 Mock/网络/曝光/点击仍待完成。Harmony atomic EACCES13、Android x86_64真实文件、指定USER CA缺授权、iOS/Harmony Bilibili模拟器App缺失保留。Mac开盖唤醒确认继续有效。

最终统一三平台 Mac harness 的 iOS 复跑也已 terminal0，证据 mac-ios-mutations/report.json（8阶段、passed/closed、pageErrors=[]、夹具/App/backend清理确认）；最终三平台报告名称为 mac-android-mutations、mac-ios-mutations、mac-harmony-mutations。


## 2026-09-30 完整公开传输基础最终复核

完整目标保持 ACTIVE，当前 Codex 直接实现并复核最终 process owner、严格 streamed receiver、持久 host store、native pull/gate 与现有消费者。main@714da0703fffb76b58dea3bf2af9c0d5b791d8ea，保留原 dirty/空 staging；无 Pi/新代理、Git 交付、物理设备、CA/权限或生产/部署/Applications 改动。canonical dist/assets/node_modules 与已验收 Mac 包不变，仅同步无活跃消费者的隔离 mirror。

AppFileProcessOwner 新增 awaited stream，capture 共用同一进程组终止/退出/drain 路径；sink 未返回时即使子进程退出也不允许 close/lease handoff，sink 拒绝会终止实际后代。新增内部完整 pull 请求（transferId/path/100..600000ms 显式）、非负 int64 十进制串、严格 UTF-8/无重复 JSON 键 owner/begin/chunk/end、64KiB 数据块与90000字节固定帧缓冲；等待 sink，核对 offset/base64/source/total/hash/terminal，拒绝缺帧/拖尾/异常退出。changedDuringRead:true 才容许实际大小漂移；不声称原子快照。

私有 file-pulls store 在 native 派发前 sync 绑定 intent；同 ID 查询不重放，改变请求拒绝，未确认结果阻止新 ID。part 单链接/私有 UID/inode 验证，接收完成后核对正常 transport exit、原资源 quiescence 与实际落盘 SHA，稳定 metadata 后排他 link/unlink 发布，再记录 completed。主线程复核补上同 inode/size 字节被篡改的落盘 hash 校验，以及 recovered phase/source/candidate/cleanup 约束；不一致记录禁止读取、重放或 cleanup。bounded chunk 使用 bigint offsets 和 identity/size/mtime/ctime；清理只能删确认属于原 part inode 的文件。unknown/host-death intent 保留，ACK 需要原 resource 撤销证明，死 PID 不是撤销证据。假设独占 machine lease，不声称同 UID 对抗 CAS 或物理断电保证。

最终 focused54/54 零跳过、isolated device TypeScript 与脚本语法/diff check 通过。shared process owner final revision 的配置整仓 Node593/593 零跳过；随后仅 internal store invariant 修订由最终 focused54 覆盖，不冒充再次重跑整仓。真实 host native32MiB 完整 bytes/SHA、normal exit/gate drain、取消/revoke/ACK，以及真实 host SIGKILL durable intent/part 均通过。实际三平台原 SDK/CLI/MCP 修改回归 Android12/nativeCalls9、iOS11/8、Harmony11/8；均 passed/closed、cleanupErrors=[]、UI actions0，自有夹具清理与后继 lease 通过。全部阶段消费者终态退出。首次32pass1fail BigInt 安全解析失败已修复，原日志保留；中间52/53与最终54日志均保存。

证据 app-files/public-transfer-foundations/{reviewed-transfer-foundations.json,source-hashes.json,source-review.diff,mirror-source-match.json,failure-audit.json,focused-final-invariants.tap,whole-node-configured-initial.tap,*-regression/report.json}。新增模块仍内部，不是 public pull/push 完成；独立 npm/实际 Mac 本阶段未重打包。随后接三平台资源/whole budget、Driver/Runtime/SDK/CLI/MCP/HTTP/UI、完整 artifact 导出/ACK/清理，再 host-to-device staging/push 显式 create/replace atomic/direct、journal/recovery/取消和独立包/Mac 三平台验收。Demo 不替代 Bilibili；Harmony atomic EACCES13、Android x86_64 实际文件、指定 USER CA 授权、iOS/Harmony Bilibili App，以及日志 tail/App管理/耐久/完整崩溃断连断电/同条件 upstream P95/广告 Mock 网络曝光点击仍未完成。Mac 保持开盖唤醒确认继续有效。


## 2026-09-30 三平台完整 pull 私有适配与资源最终验收

完整目标仍 ACTIVE，当前 Codex 直接实现并复核最终7个阶段源/脚本差异、严格 stream/store 与 native main/files/transfers/gate、三平台资源/root/helper/撤销/关闭和原 mutation 消费链；无 Pi/新代理/Git交付/物理设备/CA权限/生产部署/Applications 改动。保留 main@714da0703fffb76b58dea3bf2af9c0d5b791d8ea 的原 dirty 与空 staging；canonical outputs/dependencies 和之前 Mac 包未改动。仅在无阶段消费者时同步/编译 mirror。

Android/Harmony 绑定明确 prepare 的原 resource/root/helper/gate，要求 manifest.transferProtocol1，流式 full pull 由共享 process owner 处理，接完整帧+normal transport exit、原 native drain 与当前 root 复核后才能发布私有 host artifact。iOS 复用原 mutation 的 durable private host preparation/ready-before-launch barrier；不向 App 安装工具，确认当前容器后原资源 revoke/remove 并持久保留撤销证据。original transferId 查回/重复先读 durable outcome，不重新准备/派发；unknown 阻止新 pull 与新 mkdir/remove。ACK 必须核对原资源撤销，bounded chunk 与 artifact remove 继续核对私有 host inode，cleanup 不改写原结果。

主线程复核修复：完整 adapter pull consumer 覆盖 native 结束后的主机核验与发布，close/release/ACK 不能提前释放所有权；已完成 native drain 但 receive callback 被实际测试 barrier 持有时，host.assertClosed 成功仍须拒绝 adapter close/release。Harmony 首轮 final release 漏检产生真实失败；源码补齐后最终通过，失败报告保留。另将整次预算提前到 original-ID/pending lookup 前；真实 slow lookup 在100ms预算后拒绝，nativeCalls 无增加且没有新 intent。预算终止新读取/派发/发布，已发出的 IO 和原资源撤销仍须等待终态，失败清理可能超过预算。host store 在 drain 后取消也不得发布完成。

最终三平台实际模拟器各13阶段 passed/closed、cleanupErrors=[]、nativeCalls5，自有 fixtureRemoved=true：16MiB 实际 binary（Android/Harmony随机；iOS固定全字节模式）完整大小与独立源 SHA 一致，256个64KiB chunk 导出再核 hash，空文件准确；重复/变化请求、原 ID 查询、真实 dispatch 后取消、unknown/new-ID阻断、原资源 revoke/ACK/part清理、artifact删除后不重建、不重放、全新 adapter 查回及后继 machine lease 均通过。Demo 仅基础能力，不是哔哩哔哩业务。

最终 isolated device TypeScript、focused55/55 零跳过、配置整仓 Node593/593 零跳过、脚本语法与 git diff --check 通过。之前initial TypeScript callback类型错误和 Harmony release真实失败保留；全部最终消费者terminal0退出，原 Harmony失败terminal1也已退出、fixtureRemoved=true/cleanupErrors=[]，其失败report.closed=false原样保留，不改写成成功。最终5个adapter/store/owner生产者字节与 mirror 一致，7个阶段源/脚本及10个复核依赖hash、实际报告/diff/failure audit保存。固定上游 mobilecli@03be42d41fb8173203498222f24325073fcdf04a Android cmd.Output / Simulator os.ReadFile 全量缓冲再次源码核对，不作总体企业级/P95优越性声明；本阶段未改 Go/重建native。

证据 app-files/pull-adapter-integration/{reviewed-pull-adapters.json,source-hashes.json,source-review.diff,mirror-source-match.json,review-dependencies.json,failure-audit.json,device-types-whole-budget.log,focused-budget-reviewed.tap,whole-node-configured-budget-reviewed.tap,android-budget-reviewed/report.json,ios-budget-reviewed/report.json,harmony-budget-reviewed/report.json}。方法仍内部 adapter，Driver/Runtime/SDK/CLI/MCP/HTTP/UI 完整 pull 尚未注册；本阶段未重打包 npm/Mac。随后接公开完整 pull/受控artifact导出/lookup/pending/ACK/remove与恢复，完成host-to-device source staging/push显式create/replace atomic/direct、journal/ACK/recovery，再独立npm/实际Mac三平台完整传输。continuous logs、App管理、长耐久/完整崩溃断连断电、同条件upstreamP95、真实哔哩哔哩广告Mock网络曝光点击，以及Harmony atomic EACCES13、Androidx86_64实际文件、指定USER CA授权、iOS/Harmony Bilibili模拟器App缺失等仍未完成。Mac开盖唤醒确认继续有效。


## 2026-10-01 当前下载验收与完整剩余范围

完整 goal 仍 ACTIVE。当前 Codex 直接实施与复核；Mac 保持开盖唤醒授权继续有效，模拟器-only、Bilibili-only、无 Pi/新代理/Git 交付/信任或权限改动/部署/Applications 替换的边界不变。

公开完整 pull 已接通 Driver/Runtime/SDK/CLI/MCP/HTTP 与 Mac 原生保存：原 ID 查回不重放、全流大小/SHA、未知结果 ACK/清理与恢复。独立安装三平台 SDK/CLI/MCP 各14阶段已通过；源码与前一修复包内真实运行时三平台 HTTP 各11阶段 passed/closed/fixtureRemoved=true、cleanupErrors=[]。这些报告属于模拟器 Demo 基础能力，不是实际哔哩哔哩业务。

最终恢复 UI 修复的 Android 实际 Mac 窗口四阶段已通过，报告 `app-files/public-pull-integration/mac-android-recovery-reviewed/report.json`：passed/closed/fixtureRemoved=true、cleanupErrors=[]。包括16MiB原生保存与独立磁盘校验、丢失回包原 ID 查回、取消后未知 ACK/清理/恢复并再次准备，以及持有完成回包跨现场切换不污染归档现场。App 正常退出、fixture/backend已关闭。重新挂载时父级浏览路径恢复为“.”；原下载请求中的路径、ID和120秒预算仍完整保留。误断言父级路径不应重置及误用“结果：completed”文本造成两次验收脚本失败，已用实际原请求展示和正确结果文案重新核对；不能计为产品失败或改写旧失败。

当前最新包 `app-files/public-pull-integration/mac-build-recovery-reviewed/mac-arm64/Vela.app` 仅新增共同恢复 UI 修复，尚待 Harmony 实际窗口、最新 iOS UI检查、最终包字节/包检查与内嵌 Node 证据关联。之前修复包 iOS 原生 Save 与三平台包内运行时通过，不冒充最新 UI 全平台通过。最近完整 Node605/605零跳过与临时目录创建失败修复已通过；后续 UI TypeScript/Vite通过；本轮 git diff --check通过。阶段源哈希/差异/失败审计汇总仍待刷新，尚不能把下载阶段记为最终交付完成。所有本轮 Android 消费者已退出后才能重新暂存镜像资产。

完整剩余清单：
- 文件：完整 public push（主机 source 暂存、create/replace、atomic/direct、journal/ACK/recovery/取消），下载覆盖已有文件、通用未知 prepare恢复、Harmony atomic EACCES13、Android x86_64实际文件验收。
- 设备管理：continuous log tail 与完整 App 管理；SDK/CLI/MCP/桌面最终能力一致性。
- 稳定性：三平台进程死亡/断连/重启/断电边界，长耐久、WebView/overlay与并行多设备共享资源矩阵。
- 产品：完整实际桌面业务链、真实哔哩哔哩广告 Mock/网络/曝光/点击自主验证、完整广告场景数据/知识与视觉比较验收。
- 性能：相同设备/数据/场景下的固定上游 P50/P95 比较，目前无整体优于开源结论。
- 分发：最终一致包、支持平台运行/通用安装说明与最终统一复核，保留未签名/未发布边界。
- 外部前提：指定 Android 模拟器 USER CA 尚无授权，iOS/Harmony 哔哩哔哩模拟器 App 尚缺；只阻塞依赖这些条件的真实业务验收。

2026-10-01 状态答复的估时为工程估计：下载当前阶段收尾约半天；完整上传约1–2工作日。其余跨平台矩阵与业务门槛尚未形成可信总排期，不能承诺今天或上述阶段估时内完成完整 goal。以完整 ACCEPTANCE-LEDGER 所有门槛为准，不以文件能力基础代替整体完成。


## 2026-10-01 最新下载边界与上传回执/工具保护/输入流复核

完整 goal 仍 ACTIVE；当前 Codex 直接实现并检查最终源码，main@714da0703fffb76b58dea3bf2af9c0d5b791d8ea，原 dirty 与空 staging 保留。无 Pi/新代理/Git 交付/物理设备/CA 或权限改动/部署/Applications 替换。

最新下载包的 Harmony 实际 Mac 四阶段已 passed/closed/fixtureRemoved=true、cleanupErrors=[]，包含原生 Save 16MiB 与磁盘 SHA、丢失回包查回、真实慢消费者取消/原 unknown ACK/清理/恢复再准备，以及持有完成跨现场切换。Android 最终四阶段同样通过。最新包字节只读核对539 runtime/247 native 与冻结 pull mirror匹配，最新包内嵌 Node11/11零跳过通过。iOS 最新原生保存16MiB及独立磁盘SHA已通过，但第二次慢读取达到实际120000ms预算后成为unknown；事件证明取消意图0，不能计取消通过。原unknown的UI ACK/清理/恢复、下一次受控取消、最新持有回包切现场和正常关闭仍未完成。先前 phase 叙述里未验证的 ACK/恢复条款已追加明确纠正（mac-ios-recovery-reviewed/provisional-phase-correction.json 和活跃 harness 的 CORRECTION phase），原日志不覆盖。原生工具仍确认 Mac 锁屏；原后端81044与App82593经工具核对仍 live，不从点击超时判断终态或重启。最终8项包验收会重暂存资产，须消费者正常终态之后执行。

上传新增严格内部 app-file-push-contract.ts：int64大小/显式 create或replace、atomic或direct、预算、源/父目录/temp/journal/目标身份、16KiB严格UTF8无重复JSON帧，只有完整归属验证的两帧拒绝属于pre-dispatch；派发后失败/缺失/损坏/异常退出保持unknown，不能重放。实际保留三平台native回执与独立journal/stat验证共59项通过；后来重试的两帧拒绝不改变原unknown。该模块尚未公开注册。

修复原生push工具保护：共享现有私有保护输入与路径/inode别名检查，在写入、发布、direct截断和完成边界复核保护祖先与已打开父目录，保护目标在派发前拒绝。正常同级create/replace保持原显式语义；无同UID对抗性CAS承诺。生成manifest新增pushProtectionProtocol1；请求受保护push必须验证新marker，旧资产仍可只读使用。新 assets仅在push-contract-integration/native-protected，不替换任何活跃pull mirror/canonical/已验收Mac包。

共同AppFileProcessOwner新增duplex输入：并行处理stdin生产者与stdout消费者，源错误/输出拒绝/取消/超时会终止所属进程组，必须等待生产者、消费者、进程退出及group确认后才允许交接。SIGTERM前仅跳过已确认不存在的group，EPERM仍保守保留，不从stdout EOF推断进程组死亡。验收夹具改为独立观察ESRCH后检查“进程已退出但源仍持有”的边界；三轮失败日志及原EPERM未知根因保留。最终owner+pull27/27零跳过，含真实16MiB/空输入、堵塞取消/超时、输入/输出错误、假完成/断管、启动失败、实际32MiB下载和host SIGKILL持久intent。原生uncached race48个顶层入口（含helper）全部通过、40.965s，vet、三个目标构建/源码与字节hash、isolated device TypeScript、脚本syntax及diff check通过。未把此前整仓605/605冒充本轮重跑。最终主线程源码复核接受上述内部范围，证据 app-files/push-contract-integration/{reviewed-push-prerequisites.json,source-review.diff,source-hashes.json,review-dependencies.json,failure-audit.json,native-bytes-reviewed.json,owner-pull-protection-reviewed.tap,contract-protection-reviewed/report.json,go-race-reviewed.jsonl}。

固定mobilecli@03be42d41fb8173203498222f24325073fcdf04a源码再核对：Android上传为adb临时push后run-as cp/cleanup，Simulator上传为os.ReadFile/os.WriteFile加词法路径检查；只作设计依据，不作总体企业级或P95优越声明。

下一步仍为真实主机source快照/流式原生source receiver、三平台输入transport、持久public push/outcome/pending/cancel/ACK/cleanup/recovery、全部消费者及最终Mac上传；不是完整上传已实现。下载覆盖、continuous tail、App管理、通用preparing恢复、完整故障/耐久/多设备共享资源/同条件P95/完整桌面与Bilibili广告业务验收等仍按总ledger推进；CA授权与iOS/Harmony Bilibili模拟器App前提、Harmony atomic EACCES13、Android x86_64实际验收保留。Demo仍不替代Bilibili。


## 2026-10-01 本地提交前的中断状态核对

本次提交是Vela实现进度快照，不是完整goal或最终设备/桌面业务验收通过。上一节的锁屏/live状态属于当时检查；其后Mac已解锁，原iOS现场经事件与run记录确认在2026-10-01T12:29:16.407Z达到7200秒预算，status=cancelled、error=运行超过时间预算、scene cleanup=complete。恢复界面时“不是实时调试会话”对应这个已结束现场，不能据此声称原unknown已恢复或取消通过。

随后工作被中断；继续核对时原工具handle81044与82593均不存在，60921/61398/9317无监听，原UI harness没有最终report.json。保留所有已有阶段输出和provisional-phase-correction.json；不将缺报告改写为成功，不从进程缺失推断原资源已经撤销。原下载unknown的ACK、主机part清理和自有fixture移除仍需后继独占租约、原binding/资源撤销与root/file/dir身份确认后处理。最新iOS完整UI验收及最终8项包检查仍待完成。

当前上传回执59项、owner/pull27项零跳过及Go race48个顶层入口通过的证据和源码复核仍仅覆盖已记录内部范围；完整主机到设备上传与其消费者、长期压力和真实Bilibili业务仍未完成。
