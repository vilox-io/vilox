# W11 收尾三件 · 设计定稿

日期 2026-12-07。用户拍板:没有下一轮,这一轮必须做完。skill 验证用 codex 不碰 claude。

## 三件

### 1. 任意本地插件目录发布

现状:publish 只能发 catalog 已有条目(别人的)。要支持把本机任意 Go 插件源码目录发到 vilox-plugins 仓。

设计:复用 publish.KindPlugin 现有通道,输入从「catalog entry ref」扩展为「本地目录路径」。
- 契约:catalog.plan 的 publish 项允许 entry.sourceId 为空(已有,workspace-local publish 豁免)+ 新增 `publishLocalPath` 参数(string,本地目录绝对路径)。binding 不变
- 后端:publishInput 检测到 publishLocalPath 时跳过 catalog 查找,直接读本地目录 manifest 校验(vendor 强制、schemaVersion、id 合法)
- 试编:发布前 `GOFLAGS=-mod=vendor go build ./...` 在本地目录跑一遍,失败则 PLAN 阶段报 PUBLISH_COMPILE_FAILED,不让进提交。复用 BuildGoPlugin 的 go 发现逻辑
- Studio:向导插件类型加「本地目录」输入(现在有,接后端真实校验),试编结果在预览前展示

### 2. 资源内嵌 content 挂载

现状:resources.Reference 要求 repository+defaultVersionPolicy(引用型)。vilox-assets 的 asset.json 是 content 内嵌。

设计:Reference 加内嵌形态,kind 分派。
- Reference 增加可选 `Content json.RawMessage`。Repository 和 Content 二选一,都有或都没有报 RESOURCE_REFERENCE_INVALID
- 内嵌型挂载:把 content 物化到 workspace `resources/<id>/` 目录(content 是对象则写 content.json;是数组按 items;是字符串按单文件),返回 Mount 指向该目录
- 引用型维持现状不动
- 版本策略:内嵌型 DefaultVersionPolicy 固定 `fixed`(内嵌内容本身就是固定的),versionPolicy 字段在内嵌型里忽略

### 3. codex 宿主验证

现状:agentpkg 只适配 claude-code(skills/commands/agents 链接到 .claude/),codex 显示 unadapted。

设计:codex 宿主适配,复用 Claude 投射同构机制。
- codex 的 skill 根:`~/.codex/skills/`(用户级)或 `<workspace>/.codex/skills/`(项目级)。看 AGENTS.md/现状 codex 实际读哪里,以其为准
- 适配:把包的 skills 链接到 codex skills 根,和 claude 同款。commands/agents 在 codex 无对应概念则不投射(标注 unsupported 而非 unadapted)
- 验证:真装一个 upstream skill 包(选最小的,比如 business-ad 里某个纯 md skill),跑 codex CLI 看 skill 是否被发现。不启 Engine 设备,codex CLI 本地跑允许

## 契约变更(我亲自做,子线程不许碰 contracts/)

1. catalog.plan params 加 `publishLocalPath`(optional string)
2. resources Reference 的 Content 字段(内部类型,不一定进契约——看 resources 是不是契约类型)
3. codex 宿主适配不改契约(agentpkg 内部)

## 防线

- 不做 claude 验证(用户明确)
- 不发明第二套 build/发布机制——试编复用 BuildGoPlugin 的 go 发现,发布复用 publish 包
- 不碰设备、不 commit
- codex 适配不发明「codex commands/agents」——codex 没这些概念就不投射,诚实标 unsupported
