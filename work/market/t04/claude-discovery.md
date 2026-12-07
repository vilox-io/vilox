# Claude Code 宿主发现机制

核实日期：2026-12-07。

## 配置根目录

Claude Code 用户级配置默认位于 `~/.claude`。设置 `CLAUDE_CONFIG_DIR` 后，用户级 skills、commands、agents 和 settings 使用该目录替代 `~/.claude`。项目级配置位于目标工作区根目录的 `.claude`。

来源：[Claude Code 配置目录](https://code.claude.com/docs/en/claude-directory)

## Skill

用户级 skill 位于 `~/.claude/skills/<skill-name>/SKILL.md`，项目级 skill 位于 `<workspace>/.claude/skills/<skill-name>/SKILL.md`。skill 入口固定为所在目录中的 `SKILL.md`。

Vilox 使用目录符号链接，把 `.claude/skills/<skill-name>` 指向安装库中的完整 skill 目录。`llmwiki` 的 `SKILL.md` 通过 `../../cli/knowledge.js` 定位随包 CLI；解析符号链接后，仍能从 `<library>/agent-packages/.../skills/llmwiki-query` 回到同一包的 `cli/knowledge.js`。

来源：[Claude Code Skills](https://code.claude.com/docs/en/skills)

## Command

用户级 command 位于 `~/.claude/commands/*.md`，项目级 command 位于 `<workspace>/.claude/commands/*.md`。Claude Code 当前把 commands 和 skills 作为入口调用方式并存。Vilox 在 command 根目录下增加包命名空间目录，例如 `.claude/commands/business-cli/mule-cleanup.md`，使来源包和 command 名称同时可见。

Claude Code 当前文档说明 custom commands 已合并进 skills。已有的 `.claude/commands/**/*.md` 继续可用，因此 Vilox 保留这一项目级投射入口，并把包条目 ID 用作命令命名空间。

来源：[Claude Code Slash commands](https://code.claude.com/docs/en/slash-commands)

## Agent

用户级 subagent 位于 `~/.claude/agents/*.md`，项目级 subagent 位于 `<workspace>/.claude/agents/*.md`。Markdown frontmatter 的 `name` 和 `description` 是发现与选择依据。

来源：[Claude Code Subagents](https://code.claude.com/docs/en/sub-agents)

## Hook 与 MCP

Claude Code 插件可以声明并加载 `hooks/hooks.json` 和 `.mcp.json`，插件内命令可使用 `${CLAUDE_PLUGIN_ROOT}`。首版将整包保存在 Vilox 安装库中，供后续宿主注册使用。当前版本只投射 skill、command 和 agent，Hook 与 MCP 在组件状态中显示未适配原因。

来源：[Claude Code Plugins reference](https://code.claude.com/docs/en/plugins-reference)

## 首版投射规则

| 组件 | 用户级目标 | 项目级目标 | 安装方式 |
| --- | --- | --- | --- |
| Skill | `~/.claude/skills/<name>` | `<workspace>/.claude/skills/<name>` | 指向安装库完整 skill 目录的符号链接 |
| Command | `~/.claude/commands/<entryId>/<path>` | `<workspace>/.claude/commands/<entryId>/<path>` | 指向安装库 Markdown 文件的符号链接 |
| Agent | `~/.claude/agents/<name>.md` | `<workspace>/.claude/agents/<name>.md` | 指向安装库 Markdown 文件的符号链接 |
| CLI | 保留在安装包内 | 保留在安装包内 | 整包复制，路径相对关系保持不变 |
| Hook | 未注册 | 未注册 | 组件列表显示 `unavailable` |
| MCP | 未注册 | 未注册 | 组件列表显示 `unavailable` |

宿主目标已存在且不是该安装包管理的同一符号链接时，安装返回 `AGENT_PACKAGE_HOST_PATH_CONFLICT`。本版本不覆盖用户现有文件。
