# Vela 开发与验证

## 环境

- Node.js 22 或更高版本
- Go（构建 `network/`）
- Android SDK 与 Python 3（Android Helper/Demo）
- Xcode、XcodeGen、可用开发团队（iOS 真机 WDA/Demo）
- DevEco Studio 与 HarmonyOS SDK（Harmony Demo）

## 常用命令

```sh
npm ci
npm run check
npm test
npm run test:network
npm run build
npm run desktop
```

Android：

```sh
python3 scripts/build-helper.py
python3 scripts/build-helper.py --demo
node scripts/install-android-helper.mjs DEVICE_SERIAL
```

iOS：

```sh
node scripts/build-ios-wda.mjs --device DEVICE_UDID --team TEAM_ID \
  --bundle-id PROFILE_BOUND_WDA_BUNDLE_BASE
node scripts/build-ios-demo.mjs --device DEVICE_UDID --team TEAM_ID \
  --bundle-id PROFILE_BOUND_DEMO_BUNDLE --install
```

iOS 真机需开启 Developer Mode 与 Enable UI Automation，并在 WDA 启动和用例执行期间保持设备解锁、屏幕点亮。一次成功运行不代表后续锁屏状态也可执行。

HarmonyOS：使用 `harmony-demo/README.md` 中的本机 DevEco/Hvigor 命令构建 HAP。真机包必须使用本机可用的调试签名；模拟器无签名安装结果不能替代真机验收。

## 三端 Demo 合同

Android、iOS 与 HarmonyOS Demo 都使用 `dev.vela.demo`，显示同一套界面并提供同一组能力：文本输入与实时回显、提交与结果回读、点击计数，以及包含 12 行样本的滚动列表。提交后统一释放输入焦点并收起键盘。

稳定语义标识为 `vela-title`、`vela-subtitle`、`vela-input`、`vela-echo`、`vela-submit`、`vela-submitted`、`vela-counter`、`vela-list` 和 `vela-row-0` 至 `vela-row-11`。平台树字段可能不同，但标识值和用户可见行为必须一致。

## 验证顺序

1. `npm run check`：TypeScript 和 Web 静态检查。
2. `npm test`：当前第一方离线合同测试。
3. `npm run test:network`：Go 代理、JSON/PB、WebSocket 与归档测试。
4. 构建三端 Demo，在明确设备上安装并跑 Provider 合同。
5. 安装三端哔哩哔哩 Debug 包，核对包身份后跑业务方案。
6. 检查最终 diff、文档链接与 `git diff --check`。

这些阶段分别报告。通过前一阶段不代表后一阶段通过。

## 测试策略

第一方 Node 测试只覆盖关键合同：当前 Store schema、Plan/Run/Verdict、证据不完整不得通过、未知动作不重放、资源清理、Bilibili JSON/PB/曝光 oracle。vendored WDA 上游测试不计入 Vela 单测数量。

设备测试必须保存真实 observation、动作回执和包/设备身份。账户、权限、证书信任、签名和真机解锁由设备持有人明确完成；Vela 不伪造这些状态。
