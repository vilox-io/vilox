# Vela

Vela 是面向哔哩哔哩广告研发与测试的本地三端自动化工作台。它把需求、明确的测试方案、设备动作、Mock、证据和业务判定放进一条可审计链路：

`TestRequest → TestPlan → RunSpec → RunAttempt → EvidenceBundle → TestReport`

Vela 当前直接支持 Android、iOS 与 HarmonyOS 真机和模拟器的 UI Driver。Android 额外支持本地 Go 代理、HTTP/JSON 与 gRPC/PB Mock，以及哔哩哔哩广告曝光关联。iOS 使用精简 WDA；HarmonyOS 使用 HDC 与系统 UiTest。每个平台只有一个 Driver，不做自动降级或未知动作重放。

## 使用

```sh
npm ci
npm run check
npm test
npm run test:network
npm run build
```

CLI 只有七个产品入口：

```sh
vela doctor
vela plan --file request.json
vela run --plan PLAN_ID --device DEVICE_ID
vela regress --plan PLAN_ID --device DEVICE_ID --baseline REPORT_ID
vela report REPORT_ID
vela debug devices
vela mcp
```

桌面开发运行：

```sh
npm run build
npm run desktop
```

Vela 不把编译通过、包安装成功、动作已派发、Mock 命中或截图变化当作业务通过。最终报告明确区分静态检查、设备运行、网络完整性、证据缺失和业务 verdict。

## 文档

- [产品设计](docs/PRODUCT.md)
- [架构与代码组织](docs/ARCHITECTURE.md)
- [哔哩哔哩自动化](docs/BILIBILI_AUTOMATION.md)
- [开发与验证](docs/DEVELOPMENT.md)
