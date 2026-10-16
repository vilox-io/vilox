# `@vilox/profile-bilibili`

该第一方包把 Bilibili 业务能力接入 Vilox：

- 广告位目录、Fixture 和 Scenario recipe；
- 抓包 Baseline 与本地 bapis descriptor snapshot；
- Bilibili Case/Scenario 校验和规划提示；
- View、Feed、wise 身份关联与业务 verdict；
- Bilibili JSON/PB Patch 语义。

包只依赖 `@vilox/wright` 的公开合同。它不拥有设备会话、Product Store、模型凭据、Desktop UI 或 Wright 执行生命周期。Go 侧协议 Hook 位于 `network/providers/bilibili/`，由 Network 二进制入口注册。

不要求安装其他内部工具或旧测试工程。JSON Fixture 只读取项目显式提供的目录；PB 使用项目选择的冻结 descriptor。可选的 `protocol.local-bapis` 需要显式 `sourceRoot`，由 Vilox 从干净 bapis 源码提交编译并保存完整 descriptor，不调用外部 protoc 或 Python PB 模块。

```sh
npm run build -w @vilox/profile-bilibili
npm run check -w @vilox/profile-bilibili
```
