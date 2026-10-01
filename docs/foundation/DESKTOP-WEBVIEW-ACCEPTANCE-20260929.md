# 桌面 WebView 面板验收（2026-09-29）

当前 Codex GPT 直接实现和复核，沿用main@714da0703fffb76b58dea3bf2af9c0d5b791d8ea，保留已有变更。当前仅Mac arm64包和显式模拟器；未使用Pi/新代理/物理设备/Git交付/信任库修改/部署/Applications替换。完整目标仍未完成。

## 实现与契约

web/src/webview-panel.tsx提供手动现场的WebView页面读取、明确选择target、节点读取、CSS定位click/fill、空文本清除和显式Shadow/iframe rootPath。按场景runId挂载，结束/自动任务/无会话禁用，iOS/Harmony明确无通道。列表不自动挑选第一个目标；每次修改或重新读取使旧inspection失效，下一次修改需要新的读取。用户可核对或显式编辑预期主页面URL；相应frame仍需自己的expectedUrl。节点清单显示scope、数量和截断，只针对共享schema的elementQuery类别，不宣称全部DOM覆盖。DOM文本/值经React文本呈现，没有HTML注入、任意JS或导航入口。

面板沿用session.webview和session.recover；由同一HostSessions/Driver执行并归档意图、结果或错误，没有新设备连接或执行后端。主界面仅在当前手动running场景允许操作；SDK daemon公开入口独立验收见[共享接口验收](WEBVIEW-PARITY-ACCEPTANCE-20260929.md)，不宣称业务HostSessions已经全部迁入daemon。原生操作预算、所有权、前台App、DOM page/context/live-node/期限检查、未知恢复与不重放仍由原生产路径实施。

src/server.ts只对实际ActionRejectedError额外返回code=ACTION_REJECTED、dispatched=false；HTTP状态仍400、旧error字段保持。web/src/api.ts的ApiError仅从这对明确标记识别派发前拒绝，不能靠错误文本分类。原生后置、网络/解析、返回形状不明确或恢复失败时UI保持修改阻断，读操作可继续核对。recover只重连取证，再要求重新列出并选择页面；填值确认/点击派发都不等于业务检查通过。

父级最终阅读实际组件与主页面接入、API错误传播、server错误类身份、HostSessions/Driver前置及恢复事件、共享输入/结果schemas、资源退出与报告。复核发现重新读取失败仍可能保留旧inspection，已在每次list/inspect/recover开始时清除旧节点；新增实际HTTP读取已完成但受控返回失败的UI负例验证不保留旧内容或自动重试。修改后实际最终源码及打包状态重新复核。

## 验证边界

工作台work.create对Demo返回“只支持哔哩哔哩已登记的客户端”属于正确准入限制；产品规则未改。UI测试使用私有临时home的实际debug.start Demo会话和引用真实run的展示work记录，只有readonly workspace.state响应额外展示Demo环境。HTTP WebView、recover、run.get、结束和Android Driver均实际执行；没有把这一展示夹具算作真实Bilibili产品工作创建/广告/Mock/业务验收。读取失败和旧响应延迟另由明确的浏览器网络夹具控制，记录与实际设备行为区分。

证据位于仓库旁work/vela-enterprise-goal/desktop-webview/。完整配置Node549/549、零失败零跳过（Python3.12.14与KNTR只读上下文路由）；静态TypeScript/网页检查通过。HTTP回归包括真正类实例的派发前标记，以及普通Error即使文本含ACTION_REJECTED仍不得标记。

最终源码Chrome+实际Service/Android模拟器source-1790749342159/report.json，最终实际打包Electron同路径packaged-1790749466744/report.json，均11阶段通过：明确选页、受控读取失败清除旧节点、中文值回读、错URL派发前拒绝、非文本控件拒绝、未知写阻断与恢复不重放、Shadow、iframe、错误root JSON未发送请求、空值清除/点击独立回读、旧inspect延迟响应不能填入已切换归档工作。两者pageErrors/cleanupErrors为空、closed/routesUnchanged=true；准备SDK会话显式关闭，拥有的daemon收到shutdown确认并通过已核对PID的零信号读取确认退出。实际Demo APK从安装路径pull并核对dceaad585b4d6dfc276bdb4cce8a933261221b9268211f0c825a04f0f4d60cc0，未改helper/CA。

最新Mac包8项检查通过（包含真正包内TLS拒绝与归档），9相关后端+全部44设备JavaScript+98网页文件+Go程序逐字节对应当前构建。独立foundation三tgz的352安装文件、strict消费者类型及实际安装后SDK/CLI/MCP14项仍与未改的foundation代码对应，详见共享接口验收；本阶段只新增workbench UI/HTTP错误标记。源与包内截图直接复核，面板在设备侧栏内滚动，节点清单单独限高。

首轮harness缺authorizeTaskTools、Demo产品准入拒绝、归档details被新挂载折叠、准备daemon退出过程探测触发EPIPE，以及平台切换保留details展开状态造成误点击折叠，均保留原失败。夹具已补授权声明/分清展示范围/按真实details状态打开/按所属PID确认daemon退出；没有调整生产准入或放宽业务判据。此前成功报告的closed只覆盖设备会话/浏览器/服务，准备daemon即时退出门槛从最终source和packaged报告起明确验证；残留所属daemon通过支持的shutdown清理，记录owned-setup-daemons-cleanup.json，未杀其他进程。

## 未完成项

该验收覆盖WebView面板与既有四个动作。非debuggable App、iOS/Harmony WebView、全部覆盖/导航/任意eval、长期压力、Windows/Linux分发与同条件上游尾延迟没有因此通过。主world performance/DOM与前台到DOM检查的既有限制继续有效，详见[WebView guard验收](WEBVIEW-GUARDS-ACCEPTANCE-20260929.md)。

真实Bilibili完整广告Mock/业务字段/点击与曝光自主链仍未通过；实际Android抓包仍0解码业务响应，指定临时用户CA授权尚未收到；iOS/Harmony模拟器Bilibili应用仍缺失。文件/日志公开API、多设备资源与崩溃恢复等总清单继续推进，不能以Demo或测试总数自评满分。完整目标ACTIVE。

## 最新包内其他消费路径

desktop-platform-workspace/run-20260929-desktop-webview-reviewed-final/report.json三个显式模拟器通过、pageErrors为空、closed=true；新增iOS/Harmony面板明确无WebView通道、没有操作按钮，API记录没有session.webview或session.recover。原缺Bilibili应用阻断继续保留，离线物理设备仅列出，未选择操作。只修正测试对details原有展开状态的读取，生产组件未改变。

desktop-interception-history/run-1790749787501/report.json四阶段通过：实际历史诊断、HTTP过滤不隐藏失败、旧查询真实后端回复不覆盖新查询、模型证据API分页；pageErrors/cleanupErrors为空、closed/routesUnchanged=true，历史仍属于失败记录时间，不证明连接发起场景。原有Go握手归因完整/目标race验收仍适用于未改的Go源，本阶段没有重复执行Go测试，也没有解码Bilibili业务响应。


## 最新进程崩溃与转发恢复验收（2026-09-30）

以 [进程崩溃与转发验收](DEVICE-CRASH-ACCEPTANCE-20260930.md) 为最新证据。AndroidDriver 的 helper/CDP 转发增加持久化 owner/分配状态与精确三元组清理；真实崩溃复现的6条泄漏已修复，未知分配明确阻断，原生/旧系统/WebView路径不吞掉所有权错误。父级复核发现的问题已修复并重新检查最终状态。当前主机完整配置 Node558/558 零跳过；源码和独立安装后各4个进程故障边界通过，安装后的SDK/CLI/MCP14项与实际Mac包WebView11阶段通过，Mac包8检查通过。9相关后端+45设备JS+98网页+Go逐字节对应，3tgz全部360安装文件与来源对应，未发布/部署。

原菜单目标偶发拒绝、未知分配一键恢复、原生命令子进程/断电/其他平台崩溃、长期压力和同条件上游比较仍未通过。原生菜单失败、分配错误曾被隐藏为超时、构建与子进程并行干扰及所有原始报告均保留，不当作产品通过。真实Bilibili完整广告自主链、指定CA授权、iOS/Harmony模拟器Bilibili应用与文件/日志API等完整门槛不因此通过；完整目标ACTIVE。
