# `@vela/profile-bilibili`

该第一方包把 Bilibili 业务能力接入 Vela：

- 广告位目录、Fixture 和 Scenario recipe；
- 抓包 Baseline 与本地 bapis descriptor snapshot；
- Bilibili Case/Scenario 校验和规划提示；
- View、Feed、wise 身份关联与业务 verdict；
- Bilibili JSON/PB Patch 语义。

包只依赖 `@vela/wright` 的公开合同。它不拥有设备会话、Product Store、模型凭据、Desktop UI 或 Wright 执行生命周期。Go 侧协议 Hook 位于 `network/providers/bilibili/`，由 Network 二进制入口注册。

```sh
npm run build -w @vela/profile-bilibili
npm run check -w @vela/profile-bilibili
```
