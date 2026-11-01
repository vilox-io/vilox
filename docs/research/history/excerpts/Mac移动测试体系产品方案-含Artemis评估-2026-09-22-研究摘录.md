# 历史研究摘录：Mac移动测试体系产品方案-含Artemis评估-2026-09-22

本文件保留原日期的源码观察、实测或来源。原提案的“采用/推荐”只表示当时研究判断，不是当前实施义务。现行方向只见 [产品方案](../../../PRODUCT-PLAN.md) 与 [落实清单](../../../IMPLEMENTATION-MATRIX.md)。未重跑这些历史实验。

原文 SHA-256：b5c728264ffba8055b0e917324a8a352b422023927f164a617783f96afce9843。

## 2. GitHub 上值得复用的项目

本轮通过 GitHub/官方网页实时读取项目说明和对应扩展文档；Artemis额外检查了固定版本的结果模型、Checker和配置。未安装或运行这些框架，也未逐一全面审计其实现。

| 项目 | 最值得借的部分 | 对本产品的选择 |
|---|---|---|
| [Google Artemis](https://github.com/google/artemis) | Android自然语言执行、CLI/Web/MCP、轻量远程SDK、Pro只读Checker与录像诊断 | **Android首要外部执行候选；产品形态重点参考** |
| [Midscene](https://github.com/web-infra-dev/midscene) | 视觉动作/断言、自定义设备接口；Test将YAML意图和自定义业务代码步骤分开 | 视觉执行候选；Test仍为Beta，先验证，暂不强制为唯一内核 |
| [Maestro](https://github.com/mobile-dev-inc/Maestro) | 可读YAML、自动等待、CLI、MCP、测试编写体验 | 学用法；可做Android/模拟器固定路径后端，当前README明确iOS真机未支持 |
| [Appium](https://github.com/appium/appium) | Driver/Client/Plugin分层、WebDriver、多平台/真机生态 | 需要通用驱动时选；装核心server不等于已有平台驱动 |
| [Airtest](https://github.com/AirtestProject/Airtest) | 图像模板操作、Python API、命令行与HTML报告 | 可参考图片/自绘界面用例体验，不替代业务验收 |
| [pytest](https://github.com/pytest-dev/pytest) | 参数化、fixture、断言与插件生态 | 开发和验证PB/字段/时序等判定组件；不再用它复制设备调度 |
| [Allure Report](https://github.com/allure-framework/allure2) | 团队可读的统一测试报告及多语言结果适配 | 优先考虑结果导出；不把商业TestOps当免费开源能力，不另造完整报表平台 |
| [Buf](https://github.com/bufbuild/buf) | PB编译、descriptor、兼容性检查、版本化schema | 复用已有内部bapis工具链优先；缺少离线schema能力时借Buf，不要求上传公共BSR |
| [grpcurl](https://github.com/fullstorydev/grpcurl) | JSON/PB转换、proto/protoset反射、CLI检查 | PB接口诊断参考；服务无reflection也可使用descriptor，不替代抓包代理 |
| [GripMock](https://github.com/bavix/gripmock) | proto/descriptor驱动mock，匹配解释、调用历史与次数验证、错误和延迟模拟 | **PB mock产品设计的强参考**；可作隔离合同测试服务器，不能未经接流验证直接替换手机代理 |
| [Robot Framework](https://github.com/robotframework/robotframework) | 测试团队可读的关键字用例、可扩展库、报告与结果合并 | 有既有Robot资产的团队可提供适配；首版不再引入第二种必学语法 |

Maestro Studio 的可视化编写体验可以参考，但项目明确 Studio 不是开源产品。目录热度和基准成绩不作为采用条件，真正比较的是你的用例、设备、协议和人工介入成本。


## 3. Artemis：为什么重要，又缺什么

检查版本：`371aa6df56880643da57b30da936e9812fb0ec66`。

### 已有、值得直接研究的能力

- Mac/Linux/Windows宿主入口；当前被测平台为Android真机或模拟器，iOS仍在roadmap。
- CLI直接运行任务，Web控制台展示设备、任务和录像回看，MCP接入编码Agent。
- `artemis-client` 通过HTTP连接设备主机，开发电脑不必安装ADB、模型或图像处理依赖；该远程客户端使用Python标准库。
- Flash为快速观察/操作循环；Pro包含Planner、Operator、执行前目标核对和只读Checker。
- 元素索引、XML/OCR、视觉定位、动作序列、Logcat及录像分析。
- 客户端提交生成任务ID，网络重试重用ID；有状态、等待、停止和能力发现接口。

这些都与“给开发/QA安装一个CLI，连接自己的手机或共享设备主机”的目标吻合。相较 mobile-jev，它更值得作为测试产品候选；mobile-jev主要是Mobilerun上的Jev手机操作Agent。

### 源码追踪后的补充

后续已将Artemis固定版本源码拉取到本地并沿执行链对照Goblin。Artemis内部本来就将task完成与tests.failed/inconclusive/unchecked分开，assert首次失败会保留；不能把允许执行收尾解释成把失败判通过。Goblin也已有独立conclusion字段。另确认Goblin当前AgentSession未直接注册整组vision工具，batch只放行vision_detect；视觉源码存在不等于所有高层工具已向Agent开放。Artemis Pro的多动作burst跳过单动作Safety Net。完整文件/函数证据另见《哥布林与Artemis源码对照-2026-09-22.md》。

### 我们不能直接继承的成功语义

固定源码显示：

- `TaskResult.succeeded` 判断 `status` 是否属于 `completed/success`。
- `CheckVerdict` 保留 `passed/failed/inconclusive`。
- `verdicts_allow_release()` 接受verify为passed或inconclusive，assert失败不阻止release，并明确不改写原verdict。

这不等于它隐瞒失败：执行流程放行和断言记录是不同语义。但我们的测试产品不能只写 `assert result.succeeded` 就认定业务用例通过。必须读取原始检查项，并与自己冻结的PB、次数、时序、视觉断言共同聚合；必需项缺失或未决就不能绿。

Flash README明确没有checkpoint verification和final report。做探索或一个局部操作可评估Flash；作为有验收要求的候选，优先比较Pro及其具体verification level，并加明确预算。默认无限循环等行为不应无条件继承。

### 团队部署与设备协作需要适配

远程客户端README明确当前daemon管理API没有内置远程认证。个人本地试验可以按其文档使用本地通道；团队使用需由内部入口提供身份、任务权限及设备授权，不能把管理端口直接作为共享测试平台。

它还会使用或安装Accessibility Helper，UIAutomator类工具可能影响该服务。因此Artemis、哥布林Agent、Appium等不能同时自主控制同一手机。一个run只能有一个UI执行owner，切后端必须等当前运行结束、清理并确认设备状态。

未在本轮核实到现成的bapi私有PB映射、JSON mock命中证明、广告计费/监测业务断言或你的XMind格式导入。它们仍需由我们的测试资产与判定层提供。

### 对99%+的判断

README报告AndroidWorld任务完成率99%+，可作为候选值得试验的信号，不能换算成你的广告用例正确率或95%人工替代率。本轮未复跑，也没有用你的原始case测它。


## 12. 源码进一步审计：可以自成产品，但要拆对模块

本轮读取本机源码，Goblin为 `b06a398342a5d33400caa2f03f6838d6e5f600d3`，bmitm插件为 `cba9069d120a459d29979e2f6e0894613874f0e0`，两处读取时tracked工作区均无修改。没有读取真实密钥或执行代理初始化。

### 可以复用的实际实现

| 自有产品模块 | 已找到的源码能力 | 重组重点 |
|---|---|---|
| PB/schema与编解码 | bmitm `schema_pool/__init__.py`；Goblin `addons/core/proto.py` | service/method→请求/返回message；JSON/PB转换；按任务固定descriptor，不依赖全局默认池 |
| 请求/返回解码 | Goblin `addons/core/bbflow.py`；bmitm `addons/grpcviewer/grpcviewer.py` | 解码body和B站metadata，保留原始字节、协议、headers/trailers与解码状态 |
| JSON mock | Goblin `addons/mock/mock_manager.py`；bmitm `addons/datamock/datamock.py` | 条件匹配、PB响应、gRPC错误/延迟；增加run范围和命中回执 |
| 流式消息 | Goblin `addons/core/stream.py` | HTTP/2 DATA片段拼装gRPC消息，保留连接/stream身份与时序；不能只解第一条message |
| 埋点解码 | Goblin `addons/neuron/neuron.py`、`tools.py`；bmitm `neuronviewer.py` | RDIO等实际载荷解码；把事件绑定原flow、device、run与动作窗口 |
| 抓包传输 | 现有mitmproxy引擎 | 保留成熟的HTTP/TLS/HTTP2实现，用产品自己的addon和会话接口管理，不重写代理协议栈 |

这里说的是复用协议实现后组成自己的模块，不是给两个桌面程序再加一个外壳。用户只安装我们的CLI/worker，运行时由产品管理自己的代理进程、设备会话和测试状态。内部依赖开源库和适配代码不影响产品独立性。

### 不能直接原样搬过来的行为

1. **JSON mock兼容策略不同。** bmitm `SchemaPool.parse_dict`第148行明确设置 `ignore_unknown_fields=True`；Goblin `_apply_grpc_mock`调用标准`json_format.Parse`，不启用该选项。旧mock能在bmitm运行，不代表每个字段实际生效。历史195条严格校验失败，可能含版本差异或解析策略差异，本轮没有逐条建立根因，不能全部标为过期。
2. **schema加载与配置耦合。** bmitm创建`GlobalSchemaPool`时启动BSR获取；Goblin导入本地pb树并使用全局descriptor池，部分import失败被吞掉。产品内应显式加载版本化descriptor，缺schema时报不可判定/准备失败；文件导入或本地分析不应顺带联网、启动线程或改全局状态。
3. **工具UI与协议处理混在一起。** bmitm loader会patch mitmweb和JSON parser；Goblin neuron addon直接注册网页handler/broadcast。新产品应保留协议和事件解析，拆掉对旧桌面/网页界面的耦合。
4. **全局调试状态不等于测试会话。** 老scene、全局清空、内存事件列表和短ID查询不能直接承担多人同时测试；需完整flow_id、run_id、设备与时间窗口、数据完整性标记和只清理本次资源。
5. **自动环境/请求修改要变成显式测试配置。** Goblin主addon包含环境和请求头调整逻辑，不能让新产品在用户只要求观察流量时隐式改请求。

新网络模块可提供`capture.start/stop`、`flow.query/get`、`mock.prepare/activate/hits/restore`、`events.query`这类内部接口。它们是拟议合同，不是已存在的新API。自然语言执行器通过接口观察和操作，测试人员无需编写这些调用。

### 制品和依赖

bmitm当前依赖Protobuf 4.21.11、mitmproxy 10.x和Python <3.13，还带数据库/WebView等桌面依赖。不能直接把整个旧环境和Artemis依赖揉进一个venv。建议独立网络worker环境，通过结构化IPC/HTTP接口与控制层交换数据，逐步验证和升级依赖。

bmitm根目录有MIT许可；本次没有在Goblin根目录发现LICENSE文件。内部实现复用与对外开源发行是不同范围，对外分发前需核对对应代码授权与第三方声明；内部bapi定义、测试数据和凭据不应打入公开制品。当前没有复制或发布源码。

### Artemis能否操作被测App、需要什么token

已核对固定版本的[环境模板](https://github.com/google/artemis/blob/371aa6df56880643da57b30da936e9812fb0ec66/.env.example)及README：

- **Android：可以作为手机操作执行器。** 连接真实Android或模拟器，启用USB调试并完成ADB授权；通过UI层级/截图操作已安装App，不要求把Artemis SDK嵌入被测App。自定义界面可走视觉定位，但该App的具体成功率仍需实测。
- **iPhone：该版本没有现成支持，iOS在roadmap。** Mac是控制电脑，并不意味着可控制所有手机平台。
- 初次任务默认可安装Accessibility Helper；模板提供禁用自动安装的开关。辅助服务装在手机上，用于读界面，不是改业务App。
- **模型API key：云模型路径需要。** 模板要求至少配置一个provider，列出Gemini/Google、OpenAI、Anthropic、OpenRouter、xAI等入口；按所选模型配置。默认Gemini路线使用相应Google/Gemini凭据，视觉子节点配置也要核对，不能假设任意key支持所有默认节点。
- **被测App登录token：普通UI操作不要求额外交给Artemis。** 测试需要登录时使用手机上的测试账号状态；协议校验使用实际捕获的请求，但授权头不应直接进入模型输入或公开报告。
- **远程Artemis token：这是团队设备服务的访问凭据。** 本地ADB模式不需要Mobilerun账号；团队远程入口的认证与模型API key是两件事，当前daemon须由外部入口补权限控制。
- **模型token消耗：会有。** 每次读屏、规划和分析都可能调用模型；软件开源不意味着模型调用免费。可以由团队设备主机统一配置计费和预算，不要求每个QA单独申请。

本轮只是源码及配置核对，没有连接或操作用户手机，没有安装helper，也没有发起付费模型调用。


## 13. 来源与验证边界

Artemis固定版本资料：

- [README](https://github.com/google/artemis/blob/371aa6df56880643da57b30da936e9812fb0ec66/README.md)：模式、平台、宿主入口及基准声明。
- [远程客户端](https://github.com/google/artemis/tree/371aa6df56880643da57b30da936e9812fb0ec66/packages/artemis-client)：开发机/设备主机分工和远程认证限制。
- [TaskResult模型](https://github.com/google/artemis/blob/371aa6df56880643da57b30da936e9812fb0ec66/packages/artemis-client/src/artemis_client/models.py)：succeeded的含义。
- [Checker实现](https://github.com/google/artemis/blob/371aa6df56880643da57b30da936e9812fb0ec66/artemis/agents/checker/checker.py)：只读证据、逐项判定及release规则。
- [配置](https://github.com/google/artemis/blob/371aa6df56880643da57b30da936e9812fb0ec66/config/artemis.jsonc)：模型/模式可配置；未在本环境验证这些服务。

Midscene官方资料：[自定义设备](https://midscenejs.com/integrate-with-any-interface)、[自定义业务Nodes](https://midscenejs.com/midscene-test/extend)、[创建运行测试](https://midscenejs.com/midscene-test/use)。其他项目来源见上表GitHub链接，本轮为实时README/文档评估，不是全面源码审计。

本机Goblin/App-Test/bmitm、两个真实线程和XMind实证沿用上一份《移动广告研发自动闭环方案》，本轮未重新运行设备。独立维护者已复核产品与OOPS分离、单一执行owner、结果语义、资产分发和修复授权边界；主任务核对实际产物和Artemis关键源码。

本轮没有安装依赖、启动服务、操作手机、运行模型推理或修改业务/工具源码。这里交付的是可以进入实现的产品方案；尚无可安装的mtest产品，也没有95%收益实测。
