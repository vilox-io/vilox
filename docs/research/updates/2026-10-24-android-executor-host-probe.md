# Android 执行器宿主核对与只读探针（2026-10-24）

为定位 ANA_AN00 的后台响应差异，主线程核对了 [android-uiautomator-server-jar 固定源码](https://github.com/openatx/android-uiautomator-server-jar/tree/1ebbe916835be9be298e619ffb859ddf157d09d1)。本轮以远程 HEAD 和新浅克隆确认提交，仅选读 Main、InstrumentShellWrapper、Workarounds、Bridge 和许可文本；没有运行上游程序或复制其实现进产品。

该项目由 ADB shell 启动 app_process，入口把 UiAutomation 交给 InstrumentShellWrapper，再承载服务；与普通 App 中的 instrumentation 宿主不同。这提供了可验证的候选方向，不能据此断言 Vilox 应直接替换宿主或性能更好。

本地自研只读探针没有注册 Vilox 测试成绩：UID2000 的 UiAutomation 初始化成功，但两次首次截图都以137退出；第二次记录 root 为 unknown。没有发送点击、输入或其他原生变更。失败原因未明确，不采用、不作为稳定性证明，也不把机制初始化当设备验收。

用户随后明确停止 ANA 排查、改用 vivo；探针均已结束，生产代码没有保留 shell／instrumentation 双实现。后续如继续此方向，应先定位宿主上下文和截图失败，再做完整生命周期及设备验收。

[逐文件范围与实际探针记录](2026-10-24-android-executor-host-probe.sources.json)。现行任务进度以 [现行落实清单（旧入口已撤销）](../../IMPLEMENTATION-MATRIX.md) 为准。
