# Harmony NEXT 接入前的源码边界

审计来源：hmdriver2 commit `3a7d6c43016274c607975bcc9f92a31d0c3248f8`，MIT，本地固定源码位于本任务 `work/hmdriver2-implementation-audit`。

可复用的是 HDC 设备通道、UiTest API 映射及节点操作概念。直接接入上游默认生命周期目前不合适：

- `_client.py` 只做一次 `recv(4096)`，响应可能分包、截断中文。
- `_UITestService.init()` 会终止所有 `uitest start-daemon singleness` 进程，并覆盖共用 `/data/local/tmp/agent.so`；MTest 必须只管理自己拥有的资源。
- 上游动作装饰器带固定 0.6 秒等待，不能作为本产品的完成条件。
- `dump_hierarchy` 当前走 HDC `uitest dumpLayout` 和文件传输，不能称为已实现快速 Socket 取树。
- 需要核实 native agent 的帧协议与所有权机制，再做有界分包读取、失联结果判定和实际 NEXT 设备验收。

当前未将这些上游行为接入生产驱动。现有发现接口能列出 HDC 设备，但这不等于支持执行或通过测试。不得把华为 Android 手机视作 Harmony NEXT 验收。

2026-09-28 后续已在 HarmonyOS 6.1 / Pura 90 模拟器完成命令通道及自有常驻 UiTest 扩展取树试验，见 [模拟器实测与接入决策](HARMONY-SIMULATOR-20260928.md)。热取树原型明显减少开销，但还未接入产品 Driver；原有生产支持边界保持不变。
