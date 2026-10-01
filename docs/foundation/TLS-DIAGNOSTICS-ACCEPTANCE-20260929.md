# TLS 抓包诊断与桌面历史查询验收

当前 Codex GPT 直接实现并复核最终差异。保留 main@714da0703fffb76b58dea3bf2af9c0d5b791d8ea 的既有改动，没有 Pi、子代理、物理设备操作、Git 提交、部署或安装桌面替换。Vela 完整企业级目标仍未完成。

## 实际发现

使用 Android 模拟器 emulator-5560 中已安装的哔哩哔哩9.14.0，真实点击工作台“开始现场”，由已持有设备所有权的 Driver 冷启动 App，再进入搜索页，不输入或提交搜索、不登录、不点击广告。抓包代理和 reverse 在结束后恢复。

原来的 Go 代理在客户端 TLS 握手失败时只写警告；NetworkWorker 丢弃了 stderr。这类连接尚无 HTTP 请求，因而不会成为 Flow。其他通道仍可能出现 HTTP 流量，所以不能用“列表非空”排除同域名的业务流量缺失，也不能据此通过零请求检查。

已安装 APK 的 Manifest 实际声明 debuggable=true 和 network_security_config。该 XML 的 debug-overrides 信任 user CA，base-config 信任 system 和内置资源。它证明配置支持用户证书，但不能证明所有原生网络库、证书固定或 QUIC 路径均遵循这份配置。此次没有安装任何 CA。

首次包内历史联调还发现：结束抓包后，输入搜索词不更新列表，因为原实现只在 active 工作的自动刷新中读取 flowQuery。该失败记录保留，并修复实际查询路径。

## 最终行为与源代码复核

- `network/interception.go` 通过固定 goproxy 版本的公开 Logger 接口记录实际客户端握手失败。只保存归一化域名/端口、原因类别、首次/最后时间和次数；不保存原始错误、查询、HTTP路径或 Headers。不伪造一条 HTTP 请求，也不把拒绝证书直接归因为某个 App。
- 每次激活保留最多128组域名/原因，以及一个域名未知的溢出计数组。溢出与正常诊断同样写入私有原子替换归档；切换激活不会删除旧诊断文件。实时快照只带当前激活的诊断，历史工作读回该运行的归档。
- `contracts/network/traffic/reports/service` 传递诊断。模型证据 API 对域名组分页，包含总组数和次数；没有 HTTP endpoint 时仍能继续翻页。归档结构或文件身份不匹配会明确失败，不默认为“无诊断”。
- `oracles` 将相关域名握手失败下的精确次数、零请求、业务字段和广告展点判定保持 inconclusive。未知域名/溢出不能证明完整性。其他域名及原生 UI 检查保持独立。已经捕获到的下界，例如至少一次成功 Mock 命中，仍可证明对应输入交付；它不证明整条业务通过。
- `sessions/check-window` 保留“没有可读通道不能以空流量通过”的约束。诊断首次/最后时间跨越窗口时保守视为可能受影响，不把累计次数当成窗口内精确次数。早于窗口的溢出不会污染之后已有可读通道的窗口；无效时间直接拒绝时序判定。
- 结果检查将诊断元数据随实际值保存，证据引用使用 `intercept_` 前缀。结果页单独显示判定时的诊断，不将其当作HTTP请求触发 `run.flow`。
- 桌面显示证书拒绝/握手失败和可展开域名列表；流量搜索不会遮住诊断。历史查询由输入变化触发单次查询，并短暂合并连续输入；轮询和查询共用响应序号，旧响应不能覆盖最新结果。保留已有项目、工作和文档请求隔离。

复核覆盖实际最终增量、Go请求/激活/快照/归档、HostSessions检查与观察窗口、模型分页和真实前端请求路径。已修复观察窗口的“只有旧失败却通过新窗口零流量”边界，并保留已证明下界的语义。增量差异和源文件散列在 `work/vela-enterprise-goal/tls-diagnostics/`。

核对的固定上游为 goproxy `0108e0fc46d3ac7b5d0b865b26c6d092fed74a9a` 的 [Logger接口](https://github.com/elazarl/goproxy/blob/0108e0fc46d3ac7b5d0b865b26c6d092fed74a9a/logger.go)、[Warnf](https://github.com/elazarl/goproxy/blob/0108e0fc46d3ac7b5d0b865b26c6d092fed74a9a/ctx.go) 和 [TLS握手路径](https://github.com/elazarl/goproxy/blob/0108e0fc46d3ac7b5d0b865b26c6d092fed74a9a/https.go)。实际 TLS 客户端测试验证该日志契约；未来依赖更换后必须继续通过。Android信任配置同时核对了[官方说明](https://developer.android.com/privacy-and-security/security-config#debug-overrides)。这是具体路径核对，不是整仓开源审计或性能优越性证明。

## 验证结果

所有证据路径均位于仓库旁 `work/vela-enterprise-goal/`，未覆盖旧失败。

| 检查 | 结果与证据 | 范围 |
| --- | --- | --- |
| 最终配置完整 Node 套件 | **532/532通过，0失败，0跳过**；`tls-diagnostics/consumer-all-configured-final.log`。使用现有 KNTR路由只读测试和 Python3.12.14代理环境 | 这是一次完整零跳过运行。此前532/529/3运行另行保留，不与旧的12项分开运行混算 |
| Go与并发 | 全套 `go test -count=1 ./...` 通过；真实 TLS 拒绝和聚合/溢出两个测试的 `-race -count=1` 通过 | 局部race检查，不代表整个产品已通过持续压力验收 |
| 真实 Android App 抓包诊断 | `bili-network/run-1790735383287/report.json`：快照25组/691次；结束后归档27组/766次。桌面提示、过滤后提示、关闭后归档读回通过；pageErrors和cleanupErrors均为空，代理恢复 | **业务前置仍未建立**：解码的哔哩哔哩业务响应为0，harness正确退出1，不记录为业务通过。stderr分类计数是另一时间范围，不与结构化快照计数混同 |
| 当前包内历史工作 | `desktop-interception-history/run-1790736886406/report.json` 四阶段通过：回读旧真实抓包、过滤保留诊断、延迟旧查询回包、模型API分页。实际 isPackaged=true，27组/745次归档，0页面错误，关闭成功，模拟器路由未变化 | 读取了较早已关闭抓包的副本；没有新增抓包、App动作或业务验收 |
| 当前包三平台环境 | `desktop-platform-workspace/run-20260929-tls-consumer-final/report.json` 通过，显式选择三个已有模拟器，0页面异常，正常关闭 | iOS与Harmony仍以“未安装哔哩哔哩”阻塞，没有用Demo替代业务验收 |
| 桌面包与源码对应 | 最新 `npm run package:mac` 和包检查7/7通过。八个改动的compiled模块、全部98个网页产物和打包Go二进制逐字节一致：`tls-diagnostics/packaged-byte-readback-consumer-final.json` | 未签名目录包，未替换 Applications；242个原生资源白名单未改变 |
| 静态与差异 | TypeScript/网页检查、脚本语法与 `git diff --check` 通过 | 与设备、业务、生产证明分开 |

首次历史搜索失败 `desktop-interception-history/run-1790734443471/` 保留。另一次平台脚本因模糊label同时匹配测试设备select和测试账号checkbox而失败，保留在 `desktop-platform-workspace/run-20260929-tls-final/`；改为exact select后重跑通过，不改变产品权限或检查语义。

最终consumer复核补齐了检查结果页的诊断展示。`scripts/test-checkpoint-images.mjs` 实际渲染组件，验证截图引用仍正确，并验证TLS诊断展示、无虚假的HTTP请求按钮及 `run.flow` 调用；这是组件夹具，不是真实业务检查通过。最新打包历史联调和三平台工作台联调均在最后consumer修复后执行。

完整套件首次重跑531/532通过，唯一失败是HostRunner空闲夹具120毫秒期限在Node子进程就绪前停止了进程；保留 `consumer-first-unit-failure.log`。产品空闲期限包含启动时间，未修改该语义。测试期限改为1500毫秒后，仍检查SIGKILL、停止原因及清理顺序：进程夹具13/13通过，随后完整配置套件532/532、零失败零跳过通过。最新包、检查、source hashes、增量差异和字节读回分别保存在 `consumer-*`、`source-hashes-consumer-final.json`、`parent-increment-consumer-final.diff` 和 `packaged-byte-readback-consumer-final.json`。

诊断 `scenarioId` 表示记录握手失败时的活动场景；Logger没有CONNECT开始时的上下文。跨激活边界延迟结束的握手不能据此证明原连接属于新场景，保守判定可能将新场景保持证据不足。此处不宣称连接起点归属或完整跨切换验收，仍需实际并发/切换证据。

## 最新增量：握手跨激活实证与最终WebView包

以下结果覆盖前表consumer阶段的套件/包版本。新增实际TLS测试将已经完成根证书/hostname验证的客户端停在附加证书策略处，切换Activate后才释放拒绝，实证诊断scenarioId属于**失败记录时的活动场景**，不能证明CONNECT起点。Go普通与溢出诊断均明确输出`attribution:failure_time_only`；严格归档契约允许旧记录缺少该字段，保留旧记录的未知状态，不补造起点归属。模型scope与桌面通知明确说明这个限制。

`handshake-boundaries/go-full.log`记录最终Go源码的完整uncached检查通过，`go-race.log`记录三个TLS诊断测试race通过；随后Go源码未变。跨切换测试不代表已建立连接起点归因，也没有改变保守业务判定。

最终Mac目录包已在WebView修复后重新构建：`webview-guards/desktop-package-final-report.json` **8/8通过**。新增包内实际TLS客户端使用空信任库拒绝loopback代理证书，读取实际打包NetworkWorker/Go快照及严格归档，0条HTTP流、worker停止成功。客户端拒绝不一定发送certificate alert，因此server原因保留实际`handshake_failed`或`certificate_rejected`，没有凭client错误强制替换分类。第一次夹具错把server原因固定为certificate_rejected而失败，原report/log保留在handshake-boundaries中；只修正夹具断言，未弱化生产分类。

最新完整配置Node **539/539通过，0失败、0跳过**；`webview-guards/node-full-configured-final.log`。最新包内历史联调`desktop-interception-history/run-1790742461514/report.json`四阶段通过，含归因限制提示，0pageErrors，closed=true；三平台环境`desktop-platform-workspace/run-20260929-webview-final/report.json`通过，显式选定原三个模拟器，0pageErrors，closed=true，iOS/Harmony缺Bilibili应用仍明确阻塞。`webview-guards/packaged-byte-readback-final.json`确认9个compiled模块（原8个后台加WebView）、全部98个web文件及Go二进制与本地当前编译内容逐字节一致。

父级直接复核Go producer、跨切换测试、严格schema/归档、模型scope、实际通知、包内fixture清理和最终WebView上下游差异。新的WebView故障、反例与完整边界见[WEBVIEW-GUARDS-ACCEPTANCE-20260929.md](WEBVIEW-GUARDS-ACCEPTANCE-20260929.md)。以上没有新增Bilibili业务通过、信任变更或连接起点归属结论。

## 待授权与剩余门槛

已准备的测试 CA 是 `work/vela-enterprise-goal/bili-network/run-1790733032287/home/network/ca.pem`，SHA-256：`75:94:8E:DE:ED:EB:AC:A1:E9:0B:DC:AC:64:DC:02:B2:69:50:31:59:F3:B9:AF:D7:01:5D:08:2F:A8:3C:F1:24`。“仅 emulator-5560 用户 CA 临时安装，验收后移除”的授权仍待确认；未进行信任变更。AGENTS要求证书/信任等外部状态变更取得明确授权。若获授权，使用 `VELA_BILI_CAPTURE_HOME` 指定这份已有home，继续复用原CA。不能换一份新CA并假定此前授权覆盖它。

仍需真实 Bilibili 广告Mock/网络/展点完整自主链路，iOS Simulator Bilibili.app、Harmony模拟器Bilibili HAP，完整桌面业务、宽场景WebView/overlay/持续回归、同条件上游尾延迟比较、崩溃恢复和完整底座API等总清单门槛。安装证书本身不能证明所有库已信任、pinning/QUIC已覆盖或广告业务通过。当前修复不支持“企业级全部完成”或“满分”结论。


## 最新共享WebView接口与分发验收

最终共享SDK/CLI/MCP的list/inspect/click/fill接入同一DeviceRuntime/Driver；父级最终源码复核发现的目标前置失败分类与inventory范围问题已修复。548/548完整配置Node零跳过、25项相关检查、源码实际Android14项与原HostSessions10项/实际延迟回调恢复通过。Mac包8项通过，8后端+44device JavaScript+98web+Go字节对应；独立3tgz消费者352文件对应、strict类型通过、安装后的SDK/CLI/MCP实际Android14项通过。当前包内历史4阶段和3平台环境通过，未签名/部署。细节与失败记录见[WEBVIEW-PARITY-ACCEPTANCE-20260929.md](WEBVIEW-PARITY-ACCEPTANCE-20260929.md)，该文档更新了此前SDK/CLI缺失状态；此前报告保留为历史证据。完整目标仍未完成；CA授权、iOS/Harmony Bilibili应用和真实广告自主链路仍未通过。桌面人用DOM面板、长期压力等独立门槛继续推进。


## 最新桌面WebView人用面板验收

同一手动会话的页面列表、明确target、DOM读取、click/fill、空值、Shadow/iframe和受控恢复现已接入桌面侧栏；HTTP仅对真实ActionRejectedError标记派发前拒绝，其他不确定失败阻断修改。父级复核后修正重新读取失败保留旧节点的问题，最终源码与真实Mac包各11阶段通过，549/549完整配置Node零跳过。Mac包8检查、9后端+44device JS+98web+Go逐字节匹配；3平台明确禁用iOS/Harmony WebView且无相应操作，包内历史4阶段再次通过。所有会话/服务/测试准备daemon清理与路由恢复已核对。

详细证据与范围以[DESKTOP-WEBVIEW-ACCEPTANCE-20260929.md](DESKTOP-WEBVIEW-ACCEPTANCE-20260929.md)为准。UI使用隔离readonly展示夹具关联真实Demo会话，产品work.create仍正确拒绝Demo；不得把它当Bilibili产品准入/广告业务验收。完整目标仍未完成；指定CA授权与iOS/Harmony Bilibili应用未收到，文件/日志API、长期压力、崩溃与共享资源、同条件上游比较等总清单继续保留。
