# MTest

完整产品形态、17 个广告位与 6 个落地旅程的覆盖账本见 [MTest 广告测试产品设计](docs/MTEST_ADVERTISING_PRODUCT.md)；当前 Mock 能力和验收边界见 [广告位驱动的智能测试数据](docs/AD_FIXTURE_ENGINE.md)；界面结构与交互原则见 [界面设计](docs/INTERFACE_DESIGN.md)。

面向开发和 QA 的本地移动验证工作台。Mac 桌面优先，当前 Codex 可作为自然语言理解与操作执行者；无需为宿主模式另配模型 API。

## 当前可用

- Android 真机 / ADB 模拟器发现、启动 App、截图、UI 树、目标复核后点击、滑动、返回与 ASCII 输入。
- XMind JSON / XML 与文本导入，保留来源路径、平台条件和资源图片。
- 固定基准与独立 Mock 场景、字段补丁、hash 校验；天马、Story 主流和部分播放页框下卡型有独立注入适配，不改原始文件。
- 独立 Go HTTP(S) 代理，动态 PB 描述、严格 JSON 转 PB、gRPC Mock 和响应 trailer 记录。
- 固定检查点、最终 UI / 前台检查、字段 / 数量 / Mock 命中检查，失败不会被之后通过覆盖。
- React 工作台、Electron Mac App、CLI 与 MCP 共用状态。
- 并发回归页预留 Android、iOS、鸿蒙和日常 Mock；同平台可选多台设备并行分片，没有固定三路上限。同设备冲突、来源覆盖、平台字段绑定与 Mock 场景在启动前检查，回归按 24 条用例分批；未证明并发隔离的旧用例保持串行。当前只有 Android 设备执行链可用，iOS/鸿蒙槽显示等待驱动，不计入通过。

并发页默认选当前 App 的平台，可按来源文件、套件或用例搜索；重复版本显示时间与身份，覆盖或 Mock 条件不足时直接带原来源回到智能测试设计。当前一次回归槽只覆盖一份原始来源，页面不会把它算成跨全部广告位的全量回归。

## 智能工作台

主入口是测试目标、需求文本或 XMind。广告场景地图将旧脚本参考、数据适配、已归属用例和真实运行结果分开呈现。正常使用不要求预写 Mock，也不要求准备一套截图基线。

1. 打开本轮构建 `releases/mac-arm64/MTest.app`，在项目设置中关联 App 与本地代码目录。KNTR 广告项目选择 **OOPS · KNTR 广告知识与源码导航**。
2. 输入目标并添加需求材料，选择本轮测试深度，点击“开始智能测试”。没有设备时仍能先做需求分析和测试设计。
3. 任务页展示理解依据、正常/边界/异常用例、真实数据与生成数据策略、实际进展及待确认范围。来源覆盖缺口不等于几百个要用户逐条回答的问题。
4. 连接选定 Android 设备后继续探索、采集实际响应、构造数据并验证。生成数据失败只阻塞依赖它的用例，独立的真实数据用例仍可执行；全局结果保留未完成范围。
5. 从执行与证据查看冻结检查、界面和网络请求。探索不计为验收通过。视觉检查可联合本次较早的真实截图与冻结数据判断，不把过程截图当作金图，也不由截图推断音频、连续时间窗或后台成功。

当前自动生成基准支持完整、成功、可安全表示的 HTTP GET JSON，以及已识别的播放页 unary gRPC View 响应（需要固定 PB descriptor 和请求视频身份）。PB 变体按当次上游原始响应修改已知字段，保留其余网关与未知 wire 字段；广告轮换时可用唯一业务字段选择当前卡片。`cm.sourceContentItem` 框下广告可按本次 View 身份关联 `fees/wise`，从来源明确的用例冻结 `show`、`strict_show` 次数并自动判定。`cmUnderPlayer` 原生框下、`adExtra` 等仍需各自的字段和事件适配，不能用同一条展点规则覆盖。

## OOPS、CLI 与 MCP

知识与源码导航复用 **既有 KNTR `.knowledge/query.py`** 和 **既有 `minions zhiliao`**。MTest 的 MCP 只做任务范围内的只读连接，不复制上游索引/匹配器、不新建知识库、不修改 OOPS。

OOPS 继续独立调用原 CLI，不依赖 MTest。KNTR 智能分析加载当前已安装的 `ad-cyborg-query` Owner 及实际引用契约，再选知识来源、解析路由、核实源码。仅成功的已解析导航允许后续源码检索；未知/歧义不会悄悄转成全仓搜索。调用一次导航不等于执行了整个 OOPS 工作流。

知了继续使用 Minions 的默认环境和身份；在线读取不可用时明确标注，不改走网页抓取或缓存知识。MTest 不归档这些上游工具返回的知识/契约正文；报告仅保存实际来源引用与可用性。导航脚本绑定已审查 SHA-256，版本改变需核对适配。

固定用例、Mock 场景与运行记录在“用例与数据”中查看；Mock 构造、网络与协议、手动设备会话和原始证据在“测试工具”中使用，始终沿用当前 App。冻结 suite 仍可通过 `workflow.start` 直接执行，不重写预期。

## 设备与执行入口

使用已登录的 Codex CLI，不额外索取模型密钥。需要可用 ADB 与 USB 调试授权。手机助手首次无障碍授权、测试 CA 的系统身份验证由设备持有人完成。每轮代理有归属和恢复检查；测试中不要手动覆盖其代理。

抓包覆盖实际经过代理的 HTTP(S)，不承诺包含直连、QUIC 或证书绑定流量。数据与证据默认存放 `~/.mtest`。当前智能测试实际真机全链路仍需在选定设备上验收；设计结果不是通过结果。

## 开发运行

```sh
npm ci
npm run build
npm run desktop
```

默认数据目录 `~/.mtest`，可用 `MTEST_HOME` 覆盖。CLI：

```sh
node dist/cli.js doctor
node dist/cli.js init --name 我的应用 --app-id com.example.app
node dist/cli.js mcp
```

`node dist/cli.js ui` 仅是本地开发 / 可选浏览器入口，桌面用户不需要运行它。

## Codex 接入

本机已创建 `mtest-mobile` 插件。MCP 会复用本地服务，未启动时创建本地服务。新任务加载插件后可直接说“用 MTest 验证这个 App / case”。当前任务未热加载新工具时，可通过 CLI 调用同一接口。插件不读取或复制 Codex 凭据，不修改原有 OOPS。桌面启动本机 Codex CLI 作为独立测试执行进程，沿用现有登录与模型配置。

## Android 手机助手构建

```sh
npm run build:helper
```

使用已安装的 Android SDK 35 / build-tools 35.0.0 和 JDK，生成 `bin/mtest-helper.apk` 与哈希清单。独立包名 `dev.mtest.helper`，源码与来源说明位于 `android-helper/`。构建使用项目本地开发签名，仅用于内部开发验收。`package:mac` 会一起构建并打包助手。

助手只在请求时读取无障碍树，带窗口、尺寸、时间和快照身份；不包含自动触摸或网络上传能力。无服务时仍可使用较慢的系统取树。采集失败不会返回旧树冒充新证据。

## 验证

```sh
npm run check
npm test
npm run test:network
npm run package:mac
```

Go 协议测试使用本地测试服务，不访问真实业务服务器；测试双向流等完整矩阵仍需补齐。真机证据与单元测试结果分别记录。

## 真实限制

这是 0.1 开发版，不是完成的 95% 自动化产品。AndroidWorld 尚未运行，未达到或证明 Artemis 对标要求。iOS / 鸿蒙只提供发现线索，执行尚未实现。Unicode 输入尚需测试 IME 适配。持续录像当前使用 Android screenrecord，每段最长 180 秒；截断有独立标记，不能用于完整时间窗的证明。

Android 支持独立 MTest CA 的安装引导、按运行配置 ADB reverse 和手机代理、设置回读及结束恢复。证书安装的系统身份验证由设备持有人完成。两份 gRPC Mock 已在实际哔哩哔哩中完成字段、命中与 UI 联合验收。代理启动或规则激活不代表手机已命中；没有命中证据就不能通过 Mock 检查。现有 Hassan 复杂规则的自动迁移（条件、业务错误等）不做有损导入，会明确拒绝并要求适配。

桌面可启动现有 Codex CLI，并仅在用户同意的任务范围内授权 MTest 工具。生成用例、动作、检查与产物回写分别记录；App 不会在未连接模型 / 宿主时伪造自主执行。独立 Responses API 模式需自行配置合适的模型服务，尚未做真实模型调用验收。

bapi 分支、完整 descriptors 与公司协议差异见 [BAPI.md](docs/BAPI.md)。在线 BSR 接入仍待内网连接恢复后的验证。

新工作流与上下文边界见 [INTELLIGENT_TESTING.md](docs/INTELLIGENT_TESTING.md)。

当前全链路优化优先级和可验收条件见 [OPTIMIZATION_AUDIT.md](docs/OPTIMIZATION_AUDIT.md)。

详细技术选型见 [ARCHITECTURE.md](docs/ARCHITECTURE.md)，实现约束见 [IMPLEMENTATION.md](docs/IMPLEMENTATION.md)。
