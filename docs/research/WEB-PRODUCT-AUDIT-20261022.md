# 网页产品与本机底座续审（历史方案）

> 本文保留当时网页方向与评审分歧。当前产品同时保留 Mac App、Web、CLI 和 MCP，Engine 按需启动、保持运行直到显式停止。本文结论仅对应旧快照，现行合同见[最终架构](../FINAL-VILOX-ARCHITECTURE.md)，历史修订见[后续记录](updates/2026-10-22-mac-runtime-lifecycle.md)；旧 Opus 结果未批准当前完整产品。

2026-10-22，`main@865edb7868df7c0dbb2a5597dada148e4cc8b23b`。用户明确只提供网页、不发行 Mac App，并要求与 Pi Opus 5.5 xhigh 继续审计再决定实施。本轮仅调研/设计/文档，不改产品源码、不构建、不启动/停止服务或设备、不改凭据、不提交 Git。

权威方案仍是[最终架构](../FINAL-VILOX-ARCHITECTURE.md)，流程与入口见[实施合同](../PRODUCT-AND-IMPLEMENTATION.md)及[CLI 参考](../CLI-REFERENCE.md)。旧 v3 审查只覆盖原快照，不能替这次网页产品方案背书。本次模型、真实读取范围、上游内容指纹见[来源登记](WEB-PRODUCT-AUDIT-20261022.sources.json)。

## 1. Mac App 与网页的实际取舍

| 项目 | 本机网页 | Mac App |
|---|---|---|
| Codex/Terminal 发起，界面查看同一工作 | 浏览器打开同一 store/workspace/entity；Engine 继续执行 | 同样必须访问共享 Engine；壳本身不提供跨入口事实 |
| 设备/代理性能 | Go/native 数据面在本机；按 capture/协议/存储/调度测量 | 相同数据面，不因装壳证明更快 |
| 托盘/系统快捷键/原生文件选择 | 没有这些原生集成；项目路径显式注册，上传为 artifact，下载走浏览器 | 更适合持续系统集成，但增加签名、壳/桥与发行维护 |
| 运行/安装 | 安装 Runtime 后打开 localhost；浏览器自己不能拉起已退出进程 | 可把启动入口放在 App；仍要处理共享 Engine 与客户端退出 |
| 本轮结论 | 作为唯一 GUI，配 CLI/MCP；逐项补齐原界面功能 | 删除 Tauri/Rust/DMG，不为相同 UI 维护两种发行 |

这是基于当前使用场景的设计判断，不是网页一定更省内存或所有应用都适合网页的排名。可参考 mitmproxy 的[同一核心、不同前端](https://docs.mitmproxy.org/stable/)与 agent-device 的[直接 typed client/daemon 生命周期](https://oss.callstack.com/agent-device/docs/client-api)；不照搬它们未必适合 Vilox 的限制/默认值。

## 2. 两轮实质讨论与父级纠正

| 轮次 | 实际结论 | 接受、反驳与修改 |
|---|---|---|
| Round 1：中性背景、冻结源码与旧方案 | changes_requested | 发现 Mac 安装耦合、缺统一启动/停止、网页借用 desktop token、跨实例机制过度。接受共用 Engine；父级纠正“token 每次启动重建”“ready pipe 必须保活”“fsync 固定成本”等无据推断。 |
| Round 2：完整前轮结论、反驳与新上游代码 | changes_requested（讨论合同） | Opus撤回上述错误；接受无 idle exit、单用户/单 store、最小恢复目录。补需求驱动监控、input 历史扫描、分组 pool、worker 关闭边界。父级拒绝无证据的通用沙箱检测、MCP 打开就可获全权 browser、特殊 token hash 哨兵、全部恢复目录只放可变 stateRoot。 |
| Round 3：source-v3 最终文档与定向 source | changes_requested | 修复恢复目录误在默认 stateRoot 内、固定 intent/派发顺序、关闭受限态仍准入精确恢复、cookie 不按端口隔离；不采纳“缺 intent 行即可断言未派发”。补明确安装不需手工启动。最终续审快照与结论见来源登记，非产品验收。 |

每轮仅 read/grep/find/ls、无 native MCP，无嵌套代理。Round 2 的一次 grep 路径错误随后改读实际 authz 文件；没有被隐去。两轮未覆盖全仓；Opus 明确没有读三端 native journal 和作者等待实现，父级随后定向补读，不能冒称它们由 Opus 全部审核。

## 3. 已修改的设计合同

- **入口**：网页、CLI、MCP；Runtime/插件安装均提供完整匹配载荷，运行文件在每用户不可变版本目录，不在插件缓存或 Mac bundle 中执行。
- **进程**：每 OS 用户一个 Engine/store；按需启动、显式停止、0.0.1 无 idle exit/LaunchAgent；status/stop 不启动，MCP initialize/tools/list 不启动，EOF/关页面不取消持久任务。早期传输 ready 与领域 recovering 分开，不等全部设备枚举才报告启动。
- **启停**：统一 bootstrap 锁、用户级 launchd 一次性作业、就绪 socket 的内核 PID 和 API 身份握手；跨 Terminal stop 固定 runtime/shutdownId，忙时拒绝，显式 drain，超时/断连不当关闭证明、不自动 kill。
- **权限**：operator/scoped 两个 UDS、共同 Auth/Dispatcher；受限通道缺 token 不升权。普通客户端不再读 Keychain 管理 token；Keychain 仍保存真实证据/CA/模型秘密。相同 UID 不是 OS 安全隔离，CLI 来源也不是人工批准证明。
- **网页**：自动单次引导换 cookie/非 cookie proof，每个敏感读取和变更都要证明，下载/媒体用受限短期 capability，不复制票据，不把秘密返回模型；MCP 新建会话不超过原权限。主机目录显式注册、artifact 上传、授权流式下载、网页模型 secret 录入，先替代旧 picker/download 才删除壳。
- **恢复**：不建多实例抢占/CAS。唯一 Engine 在副作用前可靠保存最小 per-user 关闭描述；丢库后只隔离/独立关闭，保留 inherited_unknown，不补造历史。设备 journal 已有本地持久实现，其耐崩溃/升级/重装结果仍需实测。
- **覆盖**：多目标显式 each_target 或按平台/运行环境组的 pool；不漏跑，也不悄悄倍增。未派发可组内重分配，已派发 unknown 不迁移重放。作者收集/执行共用预算，初始总数 3、收集 1 为可配置起点。
- **性能**：活动驱动枚举/探测，保留新鲜度；输入状态索引/事务世代取代每次全历史解码；候选等待与正式采集/证据分开，但输入稳定性/断言图像来源不能弱化；资源分页/游标替换事件 full 读取，预览/正式证据分预算。

## 4. 父级定向检查与实际差距

| 真实当前路径 | 检查结果（静态） | 目标处理 |
|---|---|---|
| `cmd/viloxd/main.go`、`cmd/vilox/main.go`、`client/client.go`、`api/server.go` | 用户级锁已存在；无完整跨终端 start/stop；ready 在 Recover/List 后，网页 listener 出错取消 Engine | 复用单例意图、补生命周期，分领域 readiness，web 故障不取消无关工作 |
| `desktop/src-tauri/engine_start.rs`、`main.rs` 与 packaging | Mac resource/bundle 启动耦合；kill_on_drop(false)，不能声称 App 退出一定杀 Engine | 独立 Runtime，不复用旧 App/LaunchAgent 安装路径 |
| `authority/monitor.go` | 每轮设备刷新与控制探测，各约 2 秒间隔；RequireControl 为 15 秒新鲜度 | 按订阅/活动激活，恢复控制先探测，不删准入检查 |
| `authority/observe.go`、`authority.go`、`worker/src/actionability.ts`/`index.ts` | Observe/输入校验读全输入集合；TS 稳定等待每轮调 ui.observe | Go 唯一等待、事务状态世代与有界采集；不推断 CPU 成因比例 |
| Android Journal.kt、iOS Shared/Journal.swift、Harmony native/Journal.ets | App 内 SQLite/WAL/FULL 或锁+fsync 哈希链持久文件 | 不再说 journal 仅内存；异常/重装生命周期仍待实际验证 |
| `webui/server.go`、`bridge.ts`、`native-picker.tsx`、`report-download.ts`、`Settings.tsx` | Origin 不等于独立认证；大导出 base64/Blob，浏览器缺原生目录 picker 与 secret 录入 | 按最终网页合同替代，不能只删 Rust |
| `netplane`、`evidence/publication.go`、`workersup` | 已有连接池/有界证据提交；端点分配扫历史，worker 仅 Node PID 取消，无共同作者预算 | 保留已有正确能力，针对实际缺口改，不重新发明整条代理/证据链 |

以上不是全文逐行代码审计或故障根因占比报告。底座现状、目标和未实现项在主方案第 10 节分列；没跑设备/模型/性能，不提升原验收状态。

## 5. 最新上游读取范围

本次刷新 6 个默认 HEAD、取回 18 个不可变源码/文档文件，文件路径/摘要见来源 JSON；不等于重新审核总表 124 项。

| 项目与固定提交 | 本轮读取/吸收 | 不照搬 |
|---|---|---|
| [agent-device 4d5c384](https://github.com/callstack/agent-device/tree/4d5c38498c39439de69108d6df8383fcd655d0a0) | startup/ensure/launch spec、daemon、MCP、client API；薄入口/资源身份/直接客户端 | 超时自动 TERM/KILL、embedded owner、默认 idle exit |
| [MobileNext c659f8e](https://github.com/mobile-next/mobile-mcp/tree/c659f8ee34873a832adea7daca9c69172d887e70) | MCP server/mobilecli 的命令映射 | 每动作 shell CLI，不将其当高性能证明 |
| [mitmproxy 1210303](https://github.com/mitmproxy/mitmproxy/tree/121030332aec790983bb8f3265cbfd32e6d7ba3f) | WebMaster 同进程、app cookie/XSRF/fetch metadata | 复用 URL token、大 buffer/全流量广播；不另起 Python 栈 |
| [goproxy a05e922](https://github.com/elazarl/goproxy/tree/a05e9220be0b6fd84566bf0d5f5880be94f3db36) | transport/MITM/H2 和证书缓存实现作针对性对照 | 默认 H2 关闭、宽松 TLS 默认；不是完整 gRPC/Mock/证据产品，无基准不换栈 |
| [scrcpy a60891a](https://github.com/Genymobile/scrcpy/tree/a60891aea193d92e7e5c3942700eca63f9d19a5f) | FPS/分辨率/bitrate/视频缓冲边界 | 预览帧充输入来源或正式动作证明 |
| [AndroidWorld f8e78c0](https://github.com/google-research/android_world/tree/f8e78c0ab0bb8b5daa681afd0296ed0193a98f1f) | state/action 接口、AI trajectory | 固定 sleep、模型解释作业务 oracle |

性能要在同机器/系统/载荷/屏幕/协议负载下记录 p50/p95、CPU、RSS、FD、进程和完整性，保留原始分段数据；语言或网页壳选择不能代替这个结果。

浏览器隔离依据：[RFC 6265](https://www.rfc-editor.org/rfc/rfc6265#section-8.5)明确 cookie 不提供端口隔离；[同源策略](https://developer.mozilla.org/en-US/docs/Web/Security/Defenses/Same-origin_policy)的 origin 包含协议、host、port。不能仅凭 HttpOnly/SameSite 或可伪造的 Origin 判断一个本机客户端已授权。
