# W9 发布链重构 · 设计决策

日期 2026-12-07。触发原因：W8 浏览器验收发现三类发布全部失败，且进一步核查发现原设计在架构上不成立。主线程亲自接手（Sartre 子线程空跑两轮，无产出，放弃委派）。

## 核心发现：原「发布插件/资源」在架构上说不通

W8 只报了三个表面 bug，但深挖后发现更严重的问题——目标仓本身不成立：

1. **没有「插件发布目标仓」**。预置插件源只有两个上游 marketplace（personal 86 条、business-ad 40 条），它们是别人维护的 Claude/agents skill 市场，目录条目是**别人的** skill 包，vilox 不该、也无权把别人安装来的包「发布」回去。上游清单格式（`.claude-plugin/marketplace.json`）里根本没有 targetPath/manifestPath 这类发布寻址概念。原代码里 targetKind `vilox-native` 指向一个不存在的仓。
2. **vilox 原生插件是代码不是市场条目**。vilox-bilibili-{ad,protocol,buildsource} 跟随 vilox 仓编译发布，不走市场仓目录。所以「发布 vilox 原生插件」这个动作本身就不存在于市场模型。
3. **资源格式不匹配**。resources/*.json 是描述符引用（proto/schema 的指针+版本策略），不是资源内容本身。把本地引用 JSON 推回资源仓意义有限；真正的资源内容在 KNTR/bapis 源码仓，跟随源码仓分支演进。

## 决策（不发明第二套机制、不为过 case 妥协）

**市场发布的真实语义只有一种：把工作区里你写的东西推给团队共享。** 对应到三类：

| 类型 | 语义 | 目标仓 | 决断 |
| --- | --- | --- | --- |
| 用例 | 工作区 cases/<id>/ 实时内容 | vilox-cases (xiqiang/vilox-cases) | 已实现且 W6 验证过，保留 |
| 资源 | 新增/更新资源引用描述符 | vilox-market (xiqiang/vilox-market) resources/ | 保留，修目标仓 |
| 插件 | 不存在合法语义 | — | **从发布向导移除**，界面只保留用例/资源两类 |

插件类型的处理：上游 skill 包的「发布」实质是「向 ai-marketplace/personal 或 business-marketplace/business-ad 提 MR」，那是上游仓自己的协作流程，不属于 vilox 市场链。界面移除「发布插件」入口，避免给用户一个必然失败的假按钮。

## 具体修法

1. **用例发布内容来源改为 case.list**（工作区实时 case，按 cases/<id>/ 目录分组，读 case.json 判断是否可发布）。不再用 catalog.list（那是别人已发布的，逆向再发布没意义）。
2. **资源目标仓从 catalog source 真实派生**：vilox-market 源（xiqiang/vilox-market）。删除前端硬编码 team-*。
3. **发布目标源改由后端 catalog source 元数据下发**：catalog.list 响应增加 sources 数组（含 id/kind/repository/ref），前端动态渲染可选目标，不再依赖前端常量。这同时修复 W8 的「源不可达被渲染成真空目录」问题（sources[].error 透出）。
4. case.list 结果增加 publishable/packageId 提示：有 cases/<id>/case.json 的顶层目录才算可发布单元。

## 验证标准（浏览器真实跑通才算完）

- 发布用例：工作区改内容 → 预览 → 提交 → vilox-cases 真实新 commit
- 发布资源：vilox-market 真实新 commit
- 每步截图到 work/market/w9/shots/

## 补充决断：vilox-market 统一资产仓的目录约定

发布插件/资源都进 xiqiang/vilox-market，目录契约沿用 publish 包已有的 entryContainsPath 规则（不发明第二套）：

- 资源：`resources/<id>.json` —— 引用描述符（proto/schema 指针+版本策略），单文件
- vilox 原生插件：`plugins/<id>/` —— 含 vilox-plugin.json 声明 + 插件源码目录
- 用例继续走 vilox-cases 独立仓（保持用例仓轻量、可独立 clone 跑测试）

catalog source 的 Publishes 能力声明：vilox-cases 接受 case，vilox-market 接受 resource+plugin，两个上游 marketplace（personal/business-ad）publishes 为空即只读。

## 范围收敛（诚实评估后的取舍）

逐个核实后，三类发布的真实可行性：

| 类型 | 决断 | 理由 |
| --- | --- | --- |
| 用例 | 完整闭环（本线程目标） | 内容就在工作区，w6 已验证过整条链路，只缺前端接对数据源和目标源 |
| 资源 | 完整闭环（本线程目标，表单式新建/更新描述符） | 描述符是 6 个字段的小 JSON，vilox 是天然编辑器。不需要编辑器 UI，表单即可生成内容并走同一条 publish 管道 |
| 插件 | 从向导移除入口 | 见上。vilox 原生插件跟随 vilox 仓代码分发，不是市场条目；上游 skill 包是别人的内容不该回发。给一个必失败的按钮比没有按钮更糟 |

不在本线程范围（诚实声明，不假装做完）：
- vilox 原生插件二进制/源码的仓外分发机制：这是构建发布系统问题，不是市场目录问题
- 上游 skill 包向 ai-marketplace/business-marketplace 提 MR：属上游仓协作流程
- resourceInputs 注入的 injectAs 声明式契约字段（w4 有正式变更请求，独立一轮）

## 资源发布的实现口径（最终）

- **更新现有资源**：列表展示 vilox-market catalog 里已有的描述符（bapis/kntr），选中后后端从 catalog cache 读当前 JSON 原样重发。这个闭环成立，且覆盖「修订描述符字段」的实际诉求——但必须说清楚：当前后端读取的是 cache 里的原始内容，如果用户没改任何字段就发布，commit 内容等于无变化。真正的「编辑后发布」需要资源编辑表单，本线程用最小表单实现（见下）。
- **新建资源**：表单六字段（id/kind/name/repository/directory/defaultVersionPolicy/description）生成描述符 JSON，走同一条 publish 管道。这是 vilox 作为资源编辑器的最小可用形态。
- entryContainsPath 已限制资源只能写 resources/<id>.json 单文件，与仓格式一致。

实现方式：资源分支在 wizard 第一步提供「新建资源」+ 现有资源列表；新建走表单，publishInput 内容来自表单序列化而非 catalog cache。这需要后端支持发布内容不由 catalog 提供——现行 publishInput 对 resource 只从 cache 读。评估后决定：新增 resource 走前端表单生成的 input 不可行（catalog.plan 契约只传 entry ref），所以后端需要扩展。

## 验收追加（2026-12-07 收尾）

用例/资源两条链浏览器真实打通并验证到 commit。证据在 evidence.md。
验证过程中额外发现并修复两个真实 bug：
1. 前端 publishPreview 伪造文件清单与写者——改用后端 catalog.plan 返回的真实预览（预览截图 60 里文件清单从空变为真实「修改 cases/w9demo/case.json」）。
2. publish 动作在 extensions/workspace.go 被 install/upgrade 的校验误伤（CATALOG_ENTRY_REF_INVALID）——校验按动作分离。

验证中发现的非缺陷事实：catalog 首次构建时四个源并行 clone，大仓（personal 903MB）在并发下被 signal killed。catalog.check 强制刷新后串行恢复，所有源 OK、131 条目。属工程稳健性观察，不是本线程范围。
