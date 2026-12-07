# T04 上游包安装验证

验证日期：2026-12-07。真实输入为 `work/market/t03/src-business-ad/plugins/llmwiki`，临时安装目录为 `work/market/t04/verify/library`，项目级 Claude 目录为 `work/market/t04/verify/workspace/.claude`。

## 编译检查

```text
$ cd engine
$ go build ./internal/extensions/...
exit 0

$ go vet ./internal/extensions/...
exit 0
```

## 执行

```text
$ cd work/market/t04/verify
$ go run -mod=mod . > result.json
exit 0
```

完整结构化输出保存在 `verify/result.json`。

## 组件解析

```json
{
  "name": "llmwiki",
  "version": "0.1.1",
  "manifests": [
    {"host": "claude-code", "path": ".claude-plugin/plugin.json"},
    {"host": "codex", "path": ".codex-plugin/plugin.json"}
  ],
  "components": [
    {"kind": "cli", "name": "knowledge", "path": "cli/knowledge.py"},
    {"kind": "cli", "name": "llmwiki-knowledge", "path": "cli/knowledge.js"},
    {"kind": "cli", "name": "session-context", "path": "cli/session-context.py"},
    {"kind": "hook", "name": "hooks", "path": "hooks/hooks.json"},
    {"kind": "skill", "name": "llmwiki-query", "path": "skills/llmwiki-query/SKILL.md"}
  ]
}
```

## 安装结果

```json
{
  "sourceId": "business-ad",
  "entryId": "llmwiki",
  "revision": "66af1893e84a7d2704f30ddb5d5754ee696afdfb",
  "contentDigest": "cf35f94bc40fd98e1a69d7faf8a00e8138f78c2847688acd0f3e83da25615bcb",
  "enabled": true,
  "workspace": ".../verify/workspace",
  "claudeRoot": ".../verify/workspace/.claude",
  "directory": ".../verify/library/agent-packages/packages/business-ad/llmwiki/66af1893e84a7d2704f30ddb5d5754ee696afdfb",
  "fileCount": 13
}
```

验证程序先删除首次安装的 skill 链接，再执行第二次安装。第二次安装返回相同的 `directory` 和 `contentDigest`，没有复制第二份包，并重新创建了缺失的 Claude Code 发现链接。

Claude Code skill 链接：

```text
workspace/.claude/skills/llmwiki-query -> .../agent-packages/packages/business-ad/llmwiki/66af1893e84a7d2704f30ddb5d5754ee696afdfb/skills/llmwiki-query
```

从链接解析后的 skill 目录按 `../../cli/knowledge.js` 得到：

```text
.../agent-packages/packages/business-ad/llmwiki/66af1893e84a7d2704f30ddb5d5754ee696afdfb/cli/knowledge.js
```

## 列出状态

```json
{
  "sourceId": "business-ad",
  "entryId": "llmwiki",
  "revision": "66af1893e84a7d2704f30ddb5d5754ee696afdfb",
  "enabled": true,
  "hosts": [
    {"host": "claude-code", "status": "partial", "scope": "project"},
    {"host": "codex", "status": "unadapted"}
  ],
  "components": [
    {"kind": "skill", "name": "llmwiki-query", "claudeAvailable": true},
    {"kind": "cli", "name": "llmwiki-knowledge", "claudeAvailable": true},
    {"kind": "hook", "name": "hooks", "claudeAvailable": false, "reason": "Claude Code hook registration is not implemented in this version"}
  ]
}
```

## 依赖状态

```json
{
  "packageState": "installed",
  "bundledClis": [
    {"name": "knowledge", "path": "cli/knowledge.py", "state": "ready"},
    {"name": "llmwiki-knowledge", "path": "cli/knowledge.js", "state": "ready"},
    {"name": "session-context", "path": "cli/session-context.py", "state": "ready"}
  ],
  "externalClis": [
    {"name": "business-cli", "state": "pending-install", "sources": ["skills/llmwiki-query/SKILL.md"]}
  ],
  "account": {
    "state": "pending-config",
    "evidence": [],
    "reason": "declared credential or configuration locations were not found: env:LLMWIKI_CLIENT_CONFIG, env:LLMWIKI_SERVER_URL, env:LLMWIKI_TOKEN, file:~/.config/llmwiki/client.json"
  }
}
```

`business-cli` 在 `llmwiki` 的 skill 文档中是可选的关联工具，报告按文档提及列为外部 CLI 状态。

## 补充样本

`fawkes-mobile-installer` 解析为一条包记录，包含 Claude/Codex 两份 manifest 与两个 skill。`business-cli` 解析出 skill、`commands/mule-cleanup.md`、Hook 和随包清理脚本。`spark-job-diagnose` 没有宿主 manifest，解析器按 `skills/` 目录约定识别出 skill，并把 Claude Code 宿主状态标为 `inferred`。三个样本的结果在 `result.json` 的 `fawkesLayout`、`businessLayout` 和 `inferredLayout` 字段。

命令目录发现覆盖根 `commands/`、`src/commands/`、`opencode/commands/` 和 `.claude/commands/`。Manifest 显式声明 command 路径时以声明为准，投射到 Claude Code 时使用 `<entryId>/<command-path>` 命名空间。

## 手动介入项

- Hook 注册未实现，`hooks/hooks.json` 在 Claude Code 状态中显示不可用。
- MCP 注册未实现，`.mcp.json` 或 manifest 内联 MCP 声明在宿主状态中显示不可用。
- Codex 宿主适配未实现，Codex manifest 与组件显示为 `unadapted`。
- 账号状态只检查文档声明的环境变量或配置文件是否存在，不执行平台调用。
