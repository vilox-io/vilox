# MTest

面向哔哩哔哩广告研发与测试的本地自主验证工作台。当前交付聚焦 Android 真机和模拟器，Mac App 为主要入口。

输入目标、需求、XMind、Word、表格或 JSON；系统负责准备条件、操作设备、采集证据并核对固定预期。日常抓包、Mock 编辑、自动验证与版本回归在同一项工作内衔接。

产品使用和判定边界见 [MTest 0.2](docs/PRODUCT_0_2.md)，实际检查与未完成验收见 [交付记录](docs/DELIVERY_0_2_20260927.md)。

## 启动

桌面用户打开 `MTest.app`。首次关联本地代码、所需 PB 描述文件和测试设备；使用已有 Codex CLI 登录，无需为宿主模式重复填写模型密钥。

源码运行：

```sh
npm ci
npm run build
npm run desktop
```

默认工作空间为 `~/.mtest`，可通过 `MTEST_HOME` 设置独立目录。

```sh
node dist/cli.js ui
node dist/cli.js test "验证广告按钮和曝光" --project-id bilibili --device DEVICE_ID --file cases.xmind
node dist/cli.js work WORK_ID
node dist/cli.js mcp
```

日常 Mock 不修改原始输入文件。版本回归保持原检查和数据条件，按实际检查点对照；共享参照不会被新结果自动覆盖。

## 验证与打包

```sh
npm run check
npm test
npm run test:network
npm run package:mac
```

助手构建使用 Python 3.12、Android SDK 和 JDK。源码没有变化时无需反复更新手机助手。打包携带自己的设备助手、网络核心和编辑器资源，不要求启动旧自动化、Goblin、bmitmproxy 或 mobile-next。

代码检查、构建、模拟器/真机、业务验收和基准成绩分别报告。不能通过少跑用例、丢掉检查或覆盖失败记录制造通过率。

## 知识、协议与设备

- 知识和源码继续复用现有 OOPS 查询契约、KNTR `.knowledge` 和 Minions，不建立竞争的知识索引。
- 本地 PB 描述文件可离线查询 RPC、字段、枚举、oneof 和 presence。协议结构不自动证明业务含义或与手机包完全匹配。
- [设备库](src/device-kit/README.md)保持独立；当前产品只展示已经接通的 Android 工作流。
- 代理只覆盖实际经过它的流量；用户信任证书、系统解锁等条件不能由程序假称完成。
- [AndroidWorld 实验记录](docs/ANDROIDWORLD_BENCHMARK.md)与广告业务验收独立；没有新的完整对照结果就不宣称达到上游成绩。

技术来源和早期调研保留在 `docs/`。这些历史材料不构成当前版本的通过声明。
