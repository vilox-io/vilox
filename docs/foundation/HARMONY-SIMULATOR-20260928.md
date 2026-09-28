# 鸿蒙模拟器：通道实测与接入决策

## 结论

选择 **HDC 管理连接 + 系统 UiTest + MTest 自有常驻扩展桥接 + 现有共享 runtime/SDK/CLI/MCP**。不用 Android Helper/APK，也不把逐次 `dumpLayout` 文件传输作为默认快速路径。本轮已在真实鸿蒙模拟器验证常驻取树原型；**还没有把鸿蒙执行器接入 MTest 产品，能力矩阵仍是 not_implemented**。

## 环境及范围

- Pura 90，HarmonyOS 6.1.0 / 软件 6.1.0.115，API 23，1320×2856；HDC 目标 `127.0.0.1:5555`。
- DevEco Studio 自带 SDK 6.1.1.125 / API 24；设备 UiTest `6.0.2.3`。
- 使用已安装的 DevEco Emulator 启动已有实例，没有重置用户数据。
- 模拟器包列表未找到哔哩哔哩。操作只覆盖系统设置列表、文件应用的搜索入口、取消登录提示及返回桌面。没有执行登录、设备重命名或提交搜索。
- 原始记录与实验源码位于任务根目录 `work/mtest-harmony-acceptance-20260928/`；Python 3.12。

## 实测

| 通道 / 操作 | 结果 |
|---|---|
| 命令取树：dumpLayout + file recv + JSON 解析 | 同一设置页 30/30，175 节点；P50 655.45 ms，P95 665.08 ms |
| 自有常驻扩展：Socket → 官方 startCapture(dumpLayout) → JSON 解析 | 热取树 30/30，175 节点；P50 27.79 ms，P95 31.23 ms |
| 常驻服务启动至连接完成 | 121.04 ms，不含首次取树 |
| 常驻首次取树 | 586.79 ms |
| 常驻期间，经命令通道滑动后的首次取树 | 642.89 ms；节点 175→185，可见文字/位置变化 |
| 四次命令滑动 | 均验证页面内容变化；动作请求 449–484 ms，事后取树 648–675 ms，分别计时 |
| 点击 / 导航 | 桌面→设置、桌面→文件、文件→搜索页、设置→关于、取消提示、返回桌面已实际执行并取树核对 |
| 输入 / 替换 / 清空 | 未验收；不能记为通过 |

所有性能数字由主机单调时钟包围真实请求，不用 Agent 自报耗时。命令计时含设备导出、文件传输和 JSON 解析，删除实验临时文件在计时外；常驻计时含 Socket 传输和 JSON 解析，主机写证据在计时外。没有调用模型。不是整个 MTest runtime 的端到端耗时，也没有测并行设备或长时运行。

两组均为同一设置列表的 175 节点，但不是随机交错试验，也未证明树的全部语义等价。28 ms 是静止页热路径；不能推广到首帧、过渡动画或任意业务页面。常驻原型每次调用官方采集，未缓存主机上一次 JSON；滑动后树变化验证了基本更新能力，不等于全面验证缓存失效。

## 源码依据与取舍

- 官方 [arkxtest 固定源码](https://github.com/openharmony/testfwk_arkxtest/tree/a9a8b4700b0b79ee0057f36de6e351d7e647a656)：`uitest/server/system_ui_controller.cpp` 连接 `AccessibilityUITestAbility` 并读取窗口/节点；`uitest/addon/extension_executor.cpp` 的 `startCapture("dumpLayout")` 同步回调 JSON。`callThroughMessage` 提供 Driver/Component API 调用入口。
- 本轮依上述扩展 C ABI 编译独立 `.so`，通过 `--extension-name` 使用唯一文件名，不覆盖 `/data/local/tmp/agent.so`；自有设备回环 Socket、随机令牌、8 MiB 帧上限、最多 64 请求、120 秒进程上限。仅开放取树与退出；动作仍经官方 uiInput 命令，**尚未验证同一常驻通道内的动作**。
- 固定官方源码比设备版本新。编译并运行成功只证明本原型所用接口在这台模拟器兼容；产品化必须做版本/ABI 握手，不能宣称兼容所有鸿蒙版本。
- hmdriver2 `3a7d6c43016274c607975bcc9f92a31d0c3248f8`：动作映射及 UiTest 思路可借鉴，但默认全局杀进程、共享 agent 文件、单次 `recv(4096)`、固定等待不应照搬。它的普通取树仍是 dumpLayout + 文件传输。
- agent-device `16e07572ab28227563fd76ab062cb375c4b7e1db` 的 `packages/platform-harmonyos/src/snapshot.ts`：借鉴唯一临时文件、ArkUI 节点归一化及截断统计；当前采集也是命令/文件方式，viewport 的短期缓存不是实时 UI 树。
- 已有 Midscene 源码快照 `packages/harmony/src/hdc.ts` / `device.ts`：借鉴命令参数边界、明确的错误解析、滑动边缘处理、截图尺寸读取；它主要提供截图与输入动作，不能据此声称已经有快速语义树。
- 本地哥布林 `device/devices/harmony.py`：取树为 `uitest dumpLayout` 后传输 JSON，截图也走设备文件；SDK 是可选的另一路。不是 Android Portal 的实现。

系统 UiTest 底层仍使用无障碍测试能力，但这台模拟器通过调试通道即可工作，未要求用户安装 Android 无障碍 Helper。手机 App 也不需要为本次取树自行开启无障碍。

## 需要按这个顺序落地

1. **设备与运行期管理**：自动找到 DevEco HDC；识别模拟器与真机，探测 OS/UiTest/ABI。每设备唯一所有者；独立扩展文件、Socket 和转发；清理只处理自己创建的资源。不能把所有 TCP 设备都猜成模拟器。
2. **常驻桥接**：在已验证 ABI 上用官方树采集和 Driver/Component API；树、点击、滑动、输入放在同一设备串行队列。握手声明版本及能力，响应带 requestId，分帧完整读取，有大小与时间边界。断线或超时后的动作返回 unknown，不自动重发。
3. **HarmonyDriver 适配共享合同**：保留 bundle/ability、window/display、bounds/origBounds、节点层级、可见/启用/点击状态。缺失字段保持未知。当前样本的 accessibilityId 会变，不能当跨快照稳定 ID。动作前刷新目标、App 与坐标空间；动作后验证预期变化。
4. **页面稳定与输入语义**：导航成功不等于动画结束。按目标与状态判定完成，读取过渡期树时不能把旧页残留当稳定结果；不能只加固定 sleep。官方 swipe 参数是速度，不是时长，需要显式转换和边界检查。文本输入、替换、清空必须独立验证，不能把 inputText 无错误当回读成功。
5. **验收再开放能力**：构建可控 ArkUI 诊断 App，覆盖中文/符号/输入清空、动态列表、弹窗、多窗口、键盘、禁用节点、锁屏、连接中断与重复请求。之后才把已通过项目加入 capabilities，再做哔哩哔哩鸿蒙包业务验收。CLI/MCP/模型策略共用这一个 Driver。

命令模式可以保留为显式诊断选项；常驻服务故障不得静默换命令模式掩盖能力或性能退化。Jev/GPT 与广告规则不进入桥接服务。

## 本轮暴露的细节与未完成项

- `uiInput` 成功输出是 `No Error`；初版探针使用过宽的 error 正则误判一次，已修正。该次是探针解析问题，不能算设备动作失败。
- 模拟器曾出现首次使用提示，期间用户也在操作。随后用户确认暂停手动操作；输入验证阶段重新采集。早期失败前置断言保留，未当成成功结果。
- 文件应用首页 Search 节点禁用，但外层可点击容器能进入搜索页；搜索页内输入仍禁用。没有强行向禁用节点注入文字。
- 尝试查看设备名称编辑，系统要求华为登录；已取消，没有登录或更改名称。输入仍缺可控诊断 App，因此未通过验收。
- 官方原始树是否覆盖所有虚拟化内容、原生与 WebView、弹窗遮挡、异常恢复仍未验证。不得默认 `treeComplete:true`。
- 主线程已检查原型源码、帧边界、临时资源所有权、实际取树结果与截图；原型成功不代表生产级驱动 review 完成。

证据：`tree-benchmark.json`、`resident-benchmark.json`、`swipe-results.json`、`launch-result.json`、`upstream.json`、原始树和截图。实验转发/进程/临时文件清理见 `cleanup.json`；模拟器保留运行方便继续使用。没有修改产品执行代码，没有提交或推送。
