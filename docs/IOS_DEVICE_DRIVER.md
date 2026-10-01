# MTest iOS 设备驱动

> 以下保留早期 MTest 方案与当时的验证记录，不代表当前实现。现行 iOS 真机和模拟器共用 `IosDriver` 与 WDA/XCTest；`ios-helper` 仅保留为本地诊断 Demo，不再是运行时依赖或桌面包资源。当前架构与限制见 [`@vela/device` 文档](../packages/device/README.md)。

## 源码研究与选型

核对了 `mobile-next/mobilecli`、`mobile-next/mobilewright` 和 `mobile-next/devicekit-ios` 的源码。`mobilecli` 是设备进程与命令入口；`mobilewright` 提供定位、等待和设备池抽象；iOS 控制核心是 `devicekit-ios` 的常驻 XCUITest runner。模拟器由 `simctl` 管理生命周期，UI 树、触摸和截图由 runner 完成。真机另有 `testmanagerd`、iOS 17+ 隧道与端口转发。因此不能把它概括为“用 simctl 点击”，也不能把 `mobilewright` 当成设备驱动。

MTest 不引入这些项目作为运行依赖，也没有复制其源码或二进制。第一阶段由 `ios-helper/Tests/BridgeUITests.swift` 实现独立的公开 XCTest runner，`src/device-kit/ios-simulator.ts` 负责按模拟器启动、命令通信与证据归一化。Android 与 iOS 的设备操作统一放在独立可编译的 `@mtest/device-kit`；Mock、设备租约与结论仍由 MTest 负责。每台模拟器使用自己的 runner 容器；命令通过仅监听本机回环的常驻连接传输，带随机会话令牌、请求 ID 和截止时间；启动就绪文件只提供连接信息，不再轮询命令文件。旧请求不能被新 runner 误读。命令结果未知或超时时停止该 runner，不自动重放点击。

## 当前可用范围

安装 Xcode 与目标 iOS Simulator Runtime 后运行 `npm run build:ios-helper`。`npm run package:mac` 会编译并随 Mac App 打包 runner。启动模拟器并安装目标 App 后，MTest 的 iOS 项目可在设备页选择该模拟器，关闭“自动数据”和“网络采集”，执行界面用例。界面观察返回控件树和截图；语义点击先取新树核对元素身份和位置，坐标点击先对比新截图；`simctl` 负责录像。

本次使用 iPhone 18 Pro 模拟器和 MTest 自带测试 App `dev.mtest.bridge.host` 实测：启动、7 个界面元素、402×874 截图、滑动、再次观察、语义点击以及一轮完整 MTest 会话均成功；会话的 UI 文本检查通过，截图、事件与视频记录成功保存。独立编译的设备库还在 Android 模拟器上无截图读取了 MTest 助手界面树（82 个元素）。此证据只证明测试 App 的 iOS 模拟器链路和 Android 观察链路，不证明哔哩哔哩 iOS、广告位、网络代理或 Mock。

真机尚需独立的签名/安装、测试 runner 启动和设备通信方案；iOS 网络代理、证书恢复、HTTP/gRPC/PB Mock 与广告埋点尚未接通。广告全量回归继续显示等待驱动/数据链路，不能用模拟器 UI smoke 结果替代。

参考源码：[mobilecli](https://github.com/mobile-next/mobilecli)、[mobilewright](https://github.com/mobile-next/mobilewright)、[devicekit-ios](https://github.com/mobile-next/devicekit-ios)。

## 2026-09-25 设备协议升级

增加 disabled/selected 状态、父子节点、树完整性和截图尺寸。树按当前窗口分别取快照，避免键盘弹出后 App 整体快照里的旧坐标。iOS 填充采用分阶段清空、回读、输入、回读；清空使用全选/剪切，填充通过模拟器剪贴板和公开 XCTest 键盘 API 完成，原剪贴板仅在仍由本次操作持有时恢复。要求目标输入控件具有唯一 accessibility identifier，不接受模糊填充。已在自有 iPhone 模拟器测试 App 验证 `广告测试123` 回读一致。

系统弹窗可以作为独立上下文观察；操作必须处于项目允许的 App 范围。`switch_context` 只绑定已处于前台的 App，不自动启动外部应用。UI-only iOS 回归可按能力进入多设备调度；iOS 网络/Mock 和 DOM WebView 仍不可用。
