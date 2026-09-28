# 底座清理与源码复核（2026-09-28）

结论：本轮实验清理完成，修复了遍历预算边界与失败诊断问题。**没有通过“底座已完善”的验收**：Vivo 滑动后的全量取树仍可能连续超时。不能用静态树速度、57 个本地测试通过或上游品牌替代这一结论。

## 清理范围

用户要求清理上一轮未采用的官方通道。删除 `work/official-driver-comparison-20260928` 下 13 项实验源码、Android 构建依赖/产物、独立 Hypium Python 环境、Xcode 技能导出副本及复制的 Harmony 扩展二进制，共 285,170,575 字节（约 272 MiB）。完整清单见该目录 `cleanup-manifest.json`。

卸载 Vivo 的 `dev.mtest.uia.probe`；以用户 0 的包列表、包路径和 instrumentation 列表核对不存在。保留 MTest Helper、Portal、用户授权、正式构建签名与原始测试结果。没有删除用户全局 Gradle/Python/Xcode 配置。没有将三个候选驱动接入产品，没有遗留实验 ADB 转发。

本轮新增诊断脚本及证据位于 `work/foundation-reaudit-20260928`，属于可复核的验收记录，不是打包依赖。此前产品未提交的改动保留，没有提交或推送。

## 实际核对的源码与取舍

版本清单：`work/foundation-reaudit-20260928/upstream-revisions.json`。核对了远端 HEAD；agent-device 和 Midscene 在本地快照后有更新，另外 fetch 后审阅了相关差异，未覆盖研究 checkout。ARTEMIS 远端 HEAD 与所用源文件版本一致。

| 项目与审阅位置 | 源码事实 | 对 MTest 的取舍 |
| --- | --- | --- |
| [mobilecli 03be42d / UiTreeSerializer.java](https://github.com/mobile-next/mobilecli/blob/03be42d41fb8173203498222f24325073fcdf04a/agents/android/java/UiTreeSerializer.java)；DeviceServer、UiAutomationFactory | 常驻 app_process + UiAutomation；取树前清缓存；可选有界 idle wait；遍历窗口与子节点 | 常驻、窗口语义值得保留。每次清缓存针对 Compose 更新竞争，不能直接宣传为提速手段；MTest 的事件缓存新鲜度仍需动态内容专项验证 |
| [ARTEMIS 371aa6d / 源码](https://github.com/google/artemis/tree/371aa6df56880643da57b30da936e9812fb0ec66)；本地 HierarchyDumper / GestureController | AccessibilityService、多窗口、节点语义、后代预取；原始根节点收集有多轮退避 | 保留已适配的窗口、节点和预取逻辑。不能把截图与树称为系统原子事务，不能把所有上游退避和等待无条件叠加 |
| [Portal d4cb7d6](https://github.com/droidrun/mobilerun-portal/tree/d4cb7d6657385488239812e776df584f890e32fd)；MobilerunAccessibilityService、AccessibilityRootResolver | 可复用最多 750 ms 的可见元素缓存，但检查包、Activity、屏幕尺寸；定时刷新 250 ms | 显式有效期和屏幕变化约束有价值。自动化验收不能把缓存回退当作新的完整树；MTest 继续保留快照编号和动作前重校验 |
| [mobilewright 0b59dc2 / locator.ts](https://github.com/mobile-next/mobilewright/blob/0b59dc25a466ba8539e54be8b9478f1d6ab734e4/packages/mobilewright-core/src/locator.ts) | 定位器等待可见、启用及 bounds 稳定；`resolveActionable` 到期分支可能接受尚未稳定节点 | 借鉴有界目标等待。MTest 不应复制到期放宽稳定性判据；保持歧义拒绝和未稳定不派发 |
| [mobile-mcp 18d0e8c / android.ts](https://github.com/mobile-next/mobile-mcp/blob/18d0e8c44ef4dbc4113d57ee917c51f2da5678d4/src/android.ts) | 本次锁定 main 的 Android 路径仍解析 UIAutomator XML；collectElements 递归读取孩子 | MCP 是产品入口，不能由名字推断其取树实现等同 mobilecli。MTest 已有递归扁平化的 Compose/父子路径回归 |
| [agent-device 4bbbfb7 / runner-client.ts](https://github.com/callstackincubator/agent-device/blob/4bbbfb70246476d5ed7950f68ea6b20bb26e043e/packages/platform-apple/src/runner/runner-client.ts)；runner-contract/session 的新提交 | 只读请求可有界重发；变更命令不重发；区分调用方期限和取消，Runner 启动有独立预算 | 继续保留请求身份、设备占用和未知结果禁止重放。MTest 上层取消与驱动内部多阶段调用之间仍应做完整故障注入，当前不能声称与上游完全等价 |
| [Midscene 2da85fc](https://github.com/web-infra-dev/midscene/tree/2da85fc6c9598ad123d145cc60f0d4c36dd002c1)；android/ui-tree-capture.ts、harmony/hdc.ts、ios/device.ts | Android 树路径是 dump 文件 + 读取，有有限重试及显示器校验；Harmony 使用 hdc/uitest。新提交主要在视觉定位协议 | 学习显示器/前台校验、视觉动作与设备适配分离。它并非天然更快的全树通道，不把视觉规划依赖塞进 Helper |
| [Appium UIAutomator2 4a81391 / AXWindowHelpers](https://github.com/appium/appium-uiautomator2-server/blob/4a8139161cbb3aad078e36539995eb734297d56e/app/src/main/java/io/appium/uiautomator2/utils/AXWindowHelpers.java) | 重置节点缓存前等待 idle；可选事件驱动的延迟清缓存；默认仍清理 | 缓存新鲜度和稳定等待必须联合验证；不照抄全局等待时长来掩盖动态页面问题 |
| [WebDriverAgent 478b4ef](https://github.com/appium/WebDriverAgent/tree/478b4ef00be2b9dcc12805418fa6e9911c9db51b)及当前 ios-wda.ts | XCTest 会话与节点查询；当前适配有前台/几何校验、输入读回、W3C pointer 滑动 | 保留已有模拟器验证过的通道。本轮没有重新执行 iOS 真机/模拟器，不宣称新的 iOS 性能结果 |
| [hmdriver2 3a7d6c4](https://github.com/codematrixer/hmdriver2/tree/3a7d6c43016274c607975bcc9f92a31d0c3248f8)；driver.py / hdc.py | `dump_hierarchy` 仍调用 uitest dumpLayout 再传文件；不能由 Agent RPC 推断全树也经 RPC | 沿用此前官方 UiTest 常驻扩展研究方向。Harmony 仍需产品适配、输入和生命周期验收，原型速度不是完成证明 |

uiautomator2 657c5d7 的超时/等待入口也做了交叉检查。内部 gradation_air 的 conftest.py 和 tests/helper.py 确认 Appium Remote + UiSelector 的调用链。此表是相关执行路径复核，不是声称逐行审计了所有仓库。

## 本轮代码改动

- `agents/android/.../HierarchyDumper.java`：在调用 `getChild` 之前检查时间、节点数、深度限制。原来只在递归入口检查，超预算后仍会对剩余兄弟节点进行 Binder 读取/预取。达到限制后停止该层继续读取，并保留 truncated 标记。
- `android-helper/.../TreeService.java`：树遍历已超时就不再额外刷新根节点；成功和失败都保留 root/traversal/validation 耗时。仍在工作线程持有操作期间采集回复的耗时，未改变动作重放策略，也未放宽 1500 ms 观察合同。
- `src/device-kit/android-tree.ts`：健康诊断透出合法、非负的分阶段耗时，过滤损坏字段。
- `scripts/build-helper.py`：产物 collectorRevision 更新为 10；新增诊断透传测试。

预算是下一次读取之前的检查，**不能强行中断已进入 Android Binder 的请求**。本轮仍出现一例约 2.13 秒的读超时，这一限制保留在证据里。

## 真机结果与明确未解决项

Vivo V2183A / `10AC5710QH0014Q`，哔哩哔哩；全部由主机 perf_counter 计时，无模型参与。准备页面不计入动作耗时。只滑动列表和切换首页推荐标签，没有进行点赞、预约、下载等账号操作。

1. revision 9 的清缓存/不清缓存交错诊断：各 4 次滑动。**8 次事后首次观察都超时**，安全地只重读一次后均取得变化的树，完整动作约 2.85–3.38 秒。每次清缓存没有解决问题。
2. 安装 revision 10 后，读取手机 base.apk SHA-256 与本地构建一致：`d5a3e0d931be6df50437847348982d33c1498b7fd0ae8e8b3a1e09c4a1b2585b`。源码/构建/手机版本对应。
3. revision 10 两轮遇到连续两次事后观察失败，脚本停止，没有继续滑动或重放动作。阶段为 `artemis-multi-window-tree`，说明此前仅看到 `validate-root` 不能认定根节点刷新慢。首次截图显示直播标签；后续依据截图切至推荐。不同标签和动态内容结果不用于计算新旧版本提升率。
4. 额外 4 次有界诊断比较立即取树与等待 750 ms 后取树：全都最终取得变化的树，但等待的两次中仍有一次首次读取超时；立即取树两次均超时后重读。完整耗时约 2.52–3.10 秒，**未将固定 750 ms 等待写入产品**。
5. 因此，本轮确认的是预算边界修复与更准确的诊断，不是滑动后高效取树已修复。后续需要区分动态内容变化、Binder 预取和遍历成本，再验证有界的目标稳定观察；不能仅增加 sleep、扩大时限、吞掉失败或沿用旧坐标。

另一个剩余正确性门槛是 Compose 异步替换内容的缓存竞争：mobilecli 源码明确记录事件已发生后旧子树仍可能再次被缓存。MTest 的 framework-events 策略还没有覆盖这种故障注入，本轮不将它标为已排除。

## 验证与主线程复核

TypeScript 编译通过；Android Java 编译、APK 签名校验通过；设备安装哈希一致；四组底座测试合计 **57/57** 通过（Android 树、ARTEMIS 适配、运行时、iOS WDA 协议）。测试覆盖健康字段、树语义、未知动作不重放等；Java 的实际超时路径另由上述设备记录佐证，不能用 Node 测试冒充 Java 真机测试。

主线程核对了本轮增量 diff、上游调用路径、输出合同与原始失败记录。57 个测试通过不代表三平台、所有场景或完整回归通过。iOS 本轮只有代码/协议回归；Harmony 本轮只有源码复核。当前不满足“完美”或“全面快于旧系统”的交付声明。

本轮证据目录：`work/foundation-reaudit-20260928`；其中 `turn-changes.diff` 区分本轮修复与之前已存在的未提交改动，`installation.json` 记录实装与清理回读，各子目录保留失败样本与完整计时口径。
