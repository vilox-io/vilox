# Vela 手机端组件

产品命名：Mac 工作台 **Vela**，手机端控制组件 **Vela Run**，独立测试样本 **Vela Demo**。协议、包 ID、证书与展示名分别管理；本次没有迁移已授权的应用身份。

| 平台 | 手机端需要什么 | 当前产品状态 |
| --- | --- | --- |
| Android | Vela Run APK；用户开启无障碍，电脑获得 ADB 授权；厂商可能另需允许后台运行 | 自有 AccessibilityService + 本地 Socket，界面只管理状态与权限 |
| iOS | Vela Run XCTest runner；模拟器可本地构建；真机需要签名、开发者模式与信任 | 源码 WDA 真机／模拟器共用通道，连接与签名状态由电脑端展示 |
| HarmonyOS | HDC 调试及系统 UiTest；不安装 Vela Run 或测试 HAP | 单一 `HarmonyDriver` 面向真机和模拟器，完成取树、截图与操作；TestKit HAP 原型仅留在独立研究目录，不能从产品会话选择 |

统一用户概念，不强行统一平台权限、安装方式或 UI 服务。iOS runner 本身没有 Android 式常驻设置页；连接、签名和健康检查主要由电脑端展示。现有真机上的旧签名包不会因本地构建自动更新。

## 从 Portal 采纳什么

审阅本地 `portal-source-audit` 中的 MainActivity.kt、activity_main.xml、ApiHandler.kt 和 keepalive/KeepAliveService.kt。

- **Connection Details**：Portal 显示 socket、IP/token、ADB 转发信息。Vela 采纳状态诊断和分层说明，使用自己的 ADB 本地 socket；不显示不存在的云连接，不把手机监听状态冒充电脑已连接。连接详情直接展示，不设展开收起或额外页尾说明。
- **File Access**：Portal 的所有文件访问用于上传、下载、删除手机文件。不是 UI 自动化的必要权限。当前 Vela 不申请该权限；Mock 与网络证据由电脑端管理。后续上传图片、读取下载结果等明确任务可增加受限文件接口，分别遵守各平台沙箱，不能承诺访问其他 App 私有目录。
- **Keep alive**：Portal 有前台服务、状态与唤醒恢复策略。不能仅复制一个开关就宣称解决厂商冻结。此次 Vivo 在用户允许后台运行后，健康查询恢复（17.5 ms，一次主机外部计时）；这不是长时间后台稳定性验收。
- **Demo 分离**：Android 输入、禁用按钮、点击、重复目标列表、WebView 测试页面迁入独立 dev.vela.demo，无无障碍或文件访问权限。iOS 原 host 标为 Vela Demo，与 runner 分离。Demo 不等于哔哩哔哩业务验收。

## 构建与品牌资产

- Android：Python 3.12 `scripts/build-helper.py`，`--demo` 生成独立 Demo；`node scripts/stage-device-assets.mjs` 校验源码后打包设备资产。
- iOS：`scripts/build-ios-helper.mjs` / `scripts/build-ios-wda.mjs`。Xcode 生成的外层 runner 不继承测试 bundle 展示名，打包时设置 Vela Run 与图标。模拟器 ad-hoc 签名；真机构建保持原签名身份与 entitlements 再签名；本轮未验证真机重签与安装。
- `assets/brand/vela-run.png` 是本次生成的品牌原图。平台尺寸由构建准备步骤导出；上游许可证与实现来源保留。

## 本轮验收

Android 新版安装至 Vivo；开启后台权限后服务可响应，本轮较早版本健康请求一次主机计时 24.7 ms；首页取树 79 节点，未包含 Demo 文案。iOS 模拟器已安装品牌化 runner，实测启动 Vela Demo 并读取 11 节点。Android Demo 已安装；其场景尚未完成全量回归。iOS 适配器 14 项本地测试通过，类型检查通过；不代表 iOS 真机签名或鸿蒙执行验收通过。

最后一版将连接详情改为常显并移除页尾说明；已构建、安装并截图核对。更新后首次读取时无障碍尚未恢复；随后系统配置显示服务已开启，读取到系统通知中心（124 节点）。未将其他页面的结果计作最终首页自动化验收。
