# mobile-next 在 MTest 底座中的位置

这三个项目是一组参考主线，不能被“采用 WDA”替代。WDA 只解决 iOS 平台核心；公共执行结构仍需吸收 mobile-next、agent-device、Midscene 的设计。

| 项目 / 固定 commit | 实际阅读的核心文件 | 采用到哪里 | 现状 |
|---|---|---|---|
| mobilecli / `03be42d41fb8173203498222f24325073fcdf04a` | `devices/android_rpc.go`; Android `UiAutomationFactory.java`, `DeviceServer.java`, `UiTreeSerializer.java`; `devices/ios_device_agent.go` | 常驻设备服务、显式设备选择、原生树/输入与连接生命周期分离；超时不重放；iOS 真机同样使用 WDA/testmanagerd 路线 | 通信/所有权原则已落地；Android UiAutomation 原生服务迁移尚未实施，当前仍是经过实测的 helper v6 |
| mobilewright / `0b59dc25a466ba8539e54be8b9478f1d6ab734e4` | `packages/mobilewright-core/src/locator.ts`, `query-engine.ts`; CLI/driver registry/device pool 入口 | 多方式定位、容器范围、可操作等待、清空后读回；测试执行语义与平台驱动解耦 | MTest locator/batch 已具备基础合同；不是已完整移植其所有断言、过滤器和设备池实现 |
| mobile-mcp / `18d0e8c44ef4dbc4113d57ee917c51f2da5678d4` | `src/mobile-device.ts`, `mobilecli.ts`, `webdriver-agent.ts`, `coordinate-mapping.ts`, `robot.ts` | MCP 调用同一底层能力；返回元素引用；明确截图像素与逻辑屏幕坐标的区别 | MTest MCP/CLI/SDK 共用 runtime；image 工具增加原始像素/逻辑屏幕尺寸与归一化坐标说明；不额外启动独立设备控制会话 |

## 关键差异和采用理由

- mobile-mcp `MobileDevice` 调用 mobilecli，屏幕元素携带 ref；MTest 不为 MCP 再写一个动作执行器，继续使用共享 snapshot/ref/receipt。
- `coordinate-mapping.ts` 明确指出 iOS 点坐标与截图像素不同。MTest 图片结果现在同时返回 screenWidth/Height、imageWidth/Height；tap_point 使用 0..1 归一化坐标，并核对截图上下文。
- mobilecli 真机源码注释和实现明确涉及 WDA、隧道、转发和设备端 agent；不能把它简化为 simctl 控制所有 iPhone。
- mobilewright query-engine 的 text、label、testId、role、type 是不同语义。MTest 的 ID 是可选条件，不是所有 iOS 输入的前提。
- mobile-mcp 读取版本的 doubleTap 仍由两次 tap 组合；MTest 不把两个独立点击冒充所有平台原生双击，继续使用原生 double-tap 命令并验证其能力。

## 代码归属

MTest 的 `operations.ts` / `command.ts` / `runtime.ts` / `locator.ts` 是参考成熟设计后的自有实现，不宣称复制了这些项目全部代码。iOS 的 `vendor/WebDriverAgent` 则是直接纳入的固定上游源码；定制差异另列在其 MTEST_PATCHES.md。Android/Harmony 未完成的采用项明确保留，不以“看过源码”代替“已经集成”。
