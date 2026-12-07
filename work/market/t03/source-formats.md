# GitLab Skill 市场源格式核实

核实时间：2026-12-06。两个分析用的 depth 1 clone 位于 `work/market/t03/src-personal` 和 `work/market/t03/src-business-ad`。

| 来源 | 远端 `main` 提交 | 清单 | 条目数 |
| --- | --- | --- | --- |
| personal | `d45fe76696cd36ea8b772e72f760abb70964a300` | `.claude-plugin/marketplace.json` | 86 |
| personal | 同上 | `.agents/plugins/marketplace.json` | 9 |
| business-ad | `66af1893e84a7d2704f30ddb5d5754ee696afdfb` | `.claude-plugin/marketplace.json` | 40 |

personal 的 `.agents` 9 个条目全部与 `.claude-plugin` 同名且指向相同目录，所以归并后仍是 86 张卡，不能相加成 95。business-ad 当前没有 `.agents/plugins/marketplace.json`。

## `.claude-plugin/marketplace.json`

顶层是 Anthropic marketplace 文档格式。personal 有 `$schema`、`name`、`version`、`description`、`owner`、`tags`、`plugins`。字段实例：

```json
{
  "$schema": "https://anthropic.com/claude-code/marketplace.schema.json",
  "name": "personal",
  "version": "1.0.0",
  "description": "个人公开AI技能库",
  "owner": {
    "name": "小旭",
    "email": "wangxu01@bilibili.com"
  },
  "tags": ["个人", "分享", "公开"],
  "plugins": []
}
```

`$schema` 在两个仓都出现。顶层 `description` 在 personal 和 business-ad 都有，`tags` 也有。`owner` 对象有 `name` 和 `email`。两个仓的顶层 `version` 都是 `"1.0.0"`，但它描述清单版本，不是任何插件的安装版本。

personal 的插件条目实际字段只有 `category`、`description`、`name`、`source`：

```json
{
  "category": "development",
  "description": "广告客户端跨端一致性评审与缺陷修复双分支交付，覆盖 Android、iOS、HarmonyOS、KNTR 和 legacy 链路",
  "name": "ad-client-tool",
  "source": "./plugins/ad-client-tool"
}
```

personal 的 `category` 可为 `development`、`test`、`utilities` 等，1 个条目没有该字段。86 个 personal 条目都没有插件 `version` 或 `author` 字段。

business-ad 使用同一顶层格式，但插件条目增加 `version` 和 `author`。真实例子：

```json
{
  "name": "example-plugin",
  "source": "./plugins/example-plugin",
  "description": "示例插件，展示 marketplace plugin 和 skill 的标准写法",
  "category": "knowledge",
  "version": "1.0.0",
  "author": {
    "name": "业务 owner 团队",
    "email": "owner@bilibili.com"
  }
}
```

40 个 business-ad 条目里 39 个有 `version`，37 个有 `author`；`prompt-mining-v2` 没有 `version`，并使用根目录外的相对路径 `./prompt-mining-v2`。当前远端还出现了 `kind`、`strict`、`skills` 等可选字段：

```json
{
  "name": "prompt-mining-v2",
  "source": "./prompt-mining-v2",
  "author": {"name": "品花技术组"},
  "strict": false,
  "skills": [
    "./skills/flush",
    "./skills/compile",
    "./skills/apply",
    "./skills/validate",
    "./skills/lint"
  ]
}
```

`common-plugin` 另外声明 `"kind": "skill-container"`。这些字段描述宿主打包方式，不能替代稳定的条目身份。

两个 `.claude-plugin` 来源的 `source` 都是相对路径字符串。实现同时接受以 `./plugins/<name>` 开头的常见形式和不带 `plugins/` 前缀的仓内目录，仍要求解析后的路径位于仓库根内。

## `.agents/plugins/marketplace.json`

personal 的 agents 清单顶层是 `name`、`interface`、`plugins`，没有 `$schema` 或 `version`：

```json
{
  "name": "personal",
  "interface": {
    "displayName": "Personal"
  },
  "plugins": []
}
```

agents 条目的 `source` 是对象，另有 `policy`：

```json
{
  "name": "vilox-dev",
  "source": {
    "source": "local",
    "path": "./plugins/vilox-dev"
  },
  "policy": {
    "installation": "AVAILABLE",
    "authentication": "ON_INSTALL"
  },
  "category": "Developer Tools"
}
```

`.agents` 9 个条目的 `source.source` 都是 `"local"`，`source.path` 都是 `./plugins/<name>`。它们没有 `description` 或 `version`。personal 的 `.claude-plugin` 对应条目有描述，目录相同；归并时以两者共同的名字和目录形成一张卡，保留 `agents`、`claude-code` 两个宿主变体及两份清单路径。

## 插件目录布局

清单的 `source` 指向插件包目录。抽样结果：

| 包 | 实际文件布局 |
| --- | --- |
| personal `ad-client-tool` | `README.md`、`skills/<skill>/SKILL.md`、`skills/<skill>/agents/openai.yaml`、`skills/<skill>/scripts/` |
| personal `infographic` | `README.md`、`skills/infographic-creation/SKILL.md`、`skills/infographic-creation/infographic.template.html`、`commands/create-infographic.md` |
| personal `vilox-dev` | `skills/`、`agents/`，同时被两份清单声明 |
| business-ad `example-plugin` | `plugin.json`、`skills/example-skill/SKILL.md` |
| business-ad `business-cli` | `README.md`、`skills/business-cli/SKILL.md`、`commands/mule-cleanup.md`、`hooks/`、`scripts/` |
| business-ad `llmwiki` | `README.md`、`skills/llmwiki-query/SKILL.md`、`cli/`、`hooks/`、`package.json`、`src/` |

包根不保证有 `plugin.json`。可搜索组件以目录约定为主。Skill 目录是 `skills/<name>/SKILL.md`，文件 frontmatter 有 `name`、`description`，business-ad 示例还带 `version` 和 `owner`。命令目录可出现为根 `commands/<name>.md`，也可出现在 `src/commands/`、`opencode/commands/`、`.claude/commands/`。实现只从包目录内提取 skill 名和命令文件名，其他 `agents/`、`hooks/`、`cli/`、`scripts/`、`package.json` 内容进入内容摘要，不作为搜索字段。

## 版本与制品事实

两个 marketplace 清单都没有 package URL、artifact URL、checksum、signature 或独立 revision 字段。能表达发布版本时，`.claude-plugin` 条目使用可选 `version` 字符串；personal 完全不声明插件版本，business-ad 也有一条未声明。实际不可变身份需要由源仓目录内容摘要和 Git 提交补充，不能用顶层的 `version: "1.0.0"`、显示名或 `category` 代替。
