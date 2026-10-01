# 设备 daemon 崩溃与 Android 转发恢复验收（2026-09-30）

当前 Codex 直接实现并复核，沿用 main@714da0703fffb76b58dea3bf2af9c0d5b791d8ea，保留已有变更。只操作明确选定的 AndroidWorldAvd/emulator-5560 和自有测试进程；没有 Pi、新代理、物理设备、Git 交付、部署、CA 修改或 Applications 替换。完整企业级/桌面/Bilibili 目标仍未完成。

## 实际故障和修复

原 DeviceRuntime 已将重启前 started 回执转为 unknown，并保留 completed 回执、禁用旧会话与控件引用。真实进程故障验收发现另一个问题：helper 和 CDP 转发只存在 AndroidTreeReader/AndroidWebViews 的内存中。原 daemon 被 SIGKILL 后，接管会话正常关闭仍留下 6 条 ADB 转发，不能把功能断言通过当作资源验收通过。

新 packages/device/src/android-forwards.ts 为同一个 AndroidDriver 的 helper/CDP 转发记录本机持久化所有权：设备 hash 目录、记录 ID、owner PID、remote socket、分配状态和确认后的 local port。默认位于既有设备锁根目录下 android-forwards；沿用 MTEST_DEVICE_LOCK_ROOT 配置。分配前先写 allocating 意图，ADB 返回合法端口后原子更新为 owned，再将结果提供给原调用者。记录目录/文件使用 0700/0600；同设备资源登记沿用 DeviceLock 排他合同。没有第二个执行后端，也没有改变公开动作或请求 ID 的含义。

新分配前，仅恢复已通过零信号检查确认退出的 owner。清理先核对持久化身份，再核对完整 serial/local/remote 三元组；不同设备、存活 owner 和被替换的映射不删除。删除失败保留记录和内存所有权，后续 close 只重试清理，不重放动作；持久化身份被改变则阻断清理。正常 close/reconnect 沿用原 helper/CDP 生命周期并清理本 Driver 的记录。

如果进程在 ADB 分配后、写回所选端口前退出，持久记录只有 allocating。生产路径无法证明哪条端口属于该意图，因此明确阻断新的分配并要求检查具体记录与 adb forward --list，不猜测、不批量删除、不默默换通道。该窗口需要有证据的显式恢复，尚无产品化的一键恢复入口。

复核和实际负例还发现：普通取树错误原本被 AndroidDriver.observe 转为 treeError，启动循环最终只给出就绪超时。新增 AndroidForwardOwnershipError 沿 ActionRejectedError 合同传播，原生观察、截图一致性复读、显式 legacy-system/Goblin 分支和 WebView discovery 均保留所有权阻断，不将其隐藏成空树、自动换通道或泛化 discovery 错误。没有放宽目标、前台、DOM 或业务检查。

## 当前验证

证据根目录为仓库旁 work/vela-enterprise-goal/device-crash/。最终静态检查、构建和 git diff --check 通过；完整配置 Node 测试在当前主机 Node26.10.0 再次执行，558/558、零失败零跳过，耗时17.25秒。配置使用现有 Python3.12.14 和只读 KNTR 上下文路由；Go 源未改，本阶段没有重复 Go 测试。

新增8个单元/合同测试覆盖分配前意图、已确认清理、真正退出 PID 的恢复、foreign/replaced tuple 保护、未知分配阻断、删除失败保留与重试、记录被改变、错误跨原生/WebView/旧系统分支传播。先前47项定向检查属于更早修订，最终558项包含最终修订。

源码最终实际进程验收 run-1790753568708/report.json 与独立安装后的 run-1790753810092/report.json 均4个边界通过：

1. 操作意图已保存、设备动作尚未执行时退出：重启后 unknown，原输入仍为空。
2. 实际 DOM 填写已完成、终态回执尚未保存时退出：重启后 unknown，独立回读保留实际输入。
3. completed 回执已保存、RPC 回复尚未送出时退出：原 SDK 连接失败，但重启后保存的 completed 回执逐字段不变。
4. 实际 helper 端口已分配、所选端口尚未写回意图时退出：新 open 明确报告未确认分配，映射和意图保持不变。仅测试夹具利用退出子进程的 IPC 端口证据，对自己的精确三元组作显式清理；这不是产品自动恢复。

前三种边界的 SDK/CLI/MCP 读取相同历史，不重发原请求；旧 session 的 snapshot/recover/act/WebView 请求均拒绝，新 session 也拒绝旧 snapshot ID。接管以 reuse 保留同一个 DOM，连续独立读取证明实际值；所有自有 daemon 均核对退出，路由恢复、cleanupErrors为空、closed=true。APK从安装路径pull并核对dceaad585b4d6dfc276bdb4cce8a933261221b9268211f0c825a04f0f4d60cc0，没有重装 helper 或更改信任库。

实际最新 Mac arm64 包8项检查通过，包括真正包内 TLS 拒绝归档。9相关后端模块、全部45设备 JavaScript、98网页文件及Go二进制逐字节对应当前构建，见 packaged-byte-readback-final.json。实际打包 Electron 的 WebView 面板11阶段通过（desktop-webview/packaged-1790753586183/report.json），页面/清理错误为空，关闭和路由恢复成功，截图直接复核。该面板沿用既有 Demo 展示夹具，不证明 Bilibili 产品准入或广告业务。

独立3个tgz未发布，新私有消费者离线安装为真实目录，三份tarball的SHA512/大小与manifest对应；全部360个包文件对照当前源码/生成物逐字节一致，包括45设备JavaScript及类型/原生产物。安装后实际SDK/CLI/MCP的4个崩溃边界与14项WebView操作通过，均已清理。类型公开面未改，先前strict消费者类型验收仍适用；本阶段没有新设跳过类型检查的选项。

## 失败记录和复核

原始6条泄漏见run-1790751282560；该最初夹具使用私有锁根，最终验收已改用真实默认全局设备锁。原条目只用于故障复现，不能证明全局竞争验收。原6条泄漏按报告中的精确三元组清理，记录baseline-owned-cleanup.json。

run-1790752069762的分配窗口曾被掩盖为NATIVE_TIMEOUT，保留原报告与精确测试资源清理记录；错误传播修复后重新验收。run-1790752946727在菜单原生动作的目标检查阶段被拒绝，尚不能确定布局、遮挡或其他原因；后续加入真实观察记录，没有重放原失败动作，也没有宣称这个偶发问题已修好。期间模拟器进程确实不存在且ADB为空，使用原AVD/5560/6144MB参数恢复启动，未重置磁盘数据。

另一次构建重生成dist与验收子进程并行，导致接管进程ERR_MODULE_NOT_FOUND；保留run-1790753461847与build-interference-failure.log。随后将构建与验收串行，按生产持久记录清理测试所有转发（build-interference-owned-cleanup.json）；不把流程干扰算作产品通过。最终源码、包和独立安装的结果均来自完成构建后的独立验收。

父级最终检查实际新模块、相对于本轮before副本的Driver/Tree差异、WebView错误传播，以及DeviceLock、Runtime初始化/close、SDK/CLI/MCP消费者和所有最终报告。复核发现持久身份重校验及错误吞没问题，已修复并重新检查最终状态。当前通过范围是上述转发/崩溃合同，不是全目标验收。

## 尚未证明

进程崩溃验收不等于断电持久性，未测试fsync/磁盘故障、原生命令子进程继续运行、其他平台runner崩溃或长期压力。旧版本没有记录的转发不能按socket名称自动归属；外部程序在核对与删除之间重绑定端口的并发行为没有原子保证。未知分配的一键恢复、菜单原生目标偶发拒绝、广泛尾延迟与同条件上游性能比较继续留在总验收清单。

固定mobilecli源03be42d41fb8173203498222f24325073fcdf04a已重新核对：devices/android_device_server.go:addForward/forwardOnFreePort使用空闲端口探测和限定cannot-bind重试；devices/avc_control.go:findForward按serial/remote发现已存在映射，WebView ensureAgentReady复用它。Vela保留ADB自动选择端口与已有guard，在明确持久owner证据上恢复资源，没有照搬socket名字即归属、端口探测重试或JVMTI注入。没有运行上游、复制实现或据此宣称速度优于上游。

真实Bilibili广告Mock/曝光/点击自主链仍未通过；Android解码业务抓包、指定临时用户CA授权、iOS/Harmony模拟器Bilibili应用、文件/日志公开API、完整桌面业务流程与共享资源等门槛仍在。完整目标ACTIVE。
