# W10 插件分发与仓结构 · 设计决策

日期 2026-12-07。本稿**部分翻案** w9/decision.md,翻案条目逐条说明理由。

## 翻案清单

### 1. 「删除发布插件」翻案 → 恢复

W9 原决策:vilox 原生插件「跟随 vilox 仓编译分发,不是市场条目」,且没有合法目标仓,故从发布向导移除。

**翻案理由**:两条前提都变了。
- 用户拍板 vilox 原生插件走**源码分发 + 安装时本机编译**——不再「跟随 vilox 仓分发」。内置三插件(ad/protocol/buildsource)仍随 vilox 包,但第三方 vilox 原生插件就是市场条目
- cm-mobile/vilox-plugins 仓已建,「没有目标仓」不存在了

W10d 已把插件类型加回发布向导。本稿正式确认该翻案。

### 2. 「vilox-market 统一资产仓」作废 → 三仓分离

W9 原决策:插件/资源都进 xiqiang/vilox-market,按 plugins/ resources/ 目录前缀区分。

**作废理由**:用户拍板按类型分仓,仓名即类型。新布局:

| 仓 | 内容 | 条目形态 |
|---|---|---|
| cm-mobile/vilox-plugins | vilox 原生 Go 插件源码 | `<id>/vilox-plugin.json` + go.mod + vendor/ + 源码 |
| cm-mobile/vilox-assets | 资源 | `<id>/asset.json` + 内容 |
| cm-mobile/vilox-cases | 用例 | `<id>/case.json` + 用例文件 |

三仓同构:仓根平铺、一个条目一个目录、文件名标记类型。xiqiang 下两仓转个人实验,不再是 preset。

### 3. 仓内「类型前缀目录」取消 → 平铺

W9/W10 早期曾沿用 upstream marketplace 的 `plugins/<id>/` 嵌套。用户指出该层在按类型分仓后是冗余,拍板平铺。upstream marketplace(混装仓)结构不受影响,扫描器对两种形态分别适配。

## 资源格式:两种都要,kind 区分(用户拍板)

asset.json 支持两种资源形态,由 `kind` 字段区分:

- **引用型**(kind 如 `protocol-descriptor`):content 里是指针——repository/directory/versionPolicy,指向 KNTR/bapis 等源码仓的 proto/schema。适合大文件、跟随源码仓演进的资源
- **内嵌型**(kind 如 `mock-rules`、`prompt-pack`):content 里就是资源本体。适合小配置、mock 规则、prompt 包等独立演进的资源

扫描适配不区分两者(都是 asset.json),资源挂载时按 kind 分派。现有 resources 包的引用型加载器保留,内嵌型挂载是下一轮新增。

## 不变的部分(W9 决策仍然有效)

- 用例发布内容来源是工作区 case.list 实时内容,不是 catalog 逆向
- 发布目标源由后端 catalog source 元数据下发,前端不硬编码
- 上游 marketplace(personal/business-ad)只读,vilox 不往回发布
- 资源编辑表单、resourceInputs 注入协议是下一轮,不在本线程假装做完
