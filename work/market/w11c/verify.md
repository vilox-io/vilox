# W11c Codex 宿主适配验证

日期：2026-12-07

实际工作目录：

`/Users/aeatho/Documents/Codex/2026-09-21/https-github-com-tianyucodings-jevharness-https/vilox-market`

分支：`feature/market`

## 宿主探测

- `~/.codex/` 存在，作为 Codex 已安装的判据。
- `~/.codex/skills/` 存在，当前已有 `playwright` 和指向外部目录的 `bilibili-skill-advisor` 软链接。
- `~/.codex/config.toml` 没有声明项目级 skills 根。本次按 W11c 限制只投射到用户级 `~/.codex/skills/`，未实现 `<workspace>/.codex/skills/`。
- 未运行 Codex CLI 任务。

## 投射结构

```text
~/.codex/skills/<skill-name>
  -> <AgentPackageManager.Root>/agent-packages/packages/<sourceId>/<entryId>/<revision>/skills/<skill-name>
```

`AgentPackageManager` 先把上游包复制到受管目录，再链接完整 skill 目录。Codex 通过该目录读取 `SKILL.md`、`references/`、`scripts/` 等同一个 skill 的内容。registry 为每个 revision 保存 `codexRoot`，升级时先撤销旧宿主链接，再建立新链接。`CODEX_HOME` 或 `CodexHome` 存在时使用该目录，否则检查 `~/.codex`。

Codex 投射只处理 `skill`。`command` 和 `agent` 的组件宿主状态为 `unsupported`，原因固定为 Codex 没有对应的包组件概念。`hook`、`mcp` 仍为 `unavailable`，本次没有扩展这两个适配面。

## exported 签名

```go
const AgentComponentUnsupported = "unsupported"
const AgentHostUnavailable = "unavailable"

type AgentPackageInstallOptions struct {
    // 既有字段省略
    CodexHome string
}

type AgentPackageInstallation struct {
    // 既有字段省略
    CodexRoot string
}

func (manager AgentPackageManager) Install(
    ctx context.Context,
    source string,
    options AgentPackageInstallOptions,
) (AgentPackageInstallation, error)
```

`Install` 的公开调用形状保持不变。新增字段允许调用方覆盖 `CODEX_HOME`，并让安装结果报告实际 Codex 根目录。

## 编译检查

在 `engine/` 执行：

```text
go build ./internal/extensions/
go vet ./internal/extensions/
```

两项退出码均为 `0`。`gofmt -l` 对本次 Go 文件无输出，`git diff --check` 退出码为 `0`。

## 真实安装

验证程序：

`work/market/w11c/verify-agentpkg/main.go`

完整输出：

`work/market/w11c/verify-agentpkg/result.json`

验证输入是 business-ad 中无 `plugin.json` 的纯 Markdown skill 包：

`/Users/aeatho/Documents/Codex/2026-12-06/vilox-bilibili-gradair-worktree-users-aeatho/work/marketplace/business-ad/plugins/spark-job-diagnose`

`AgentPackageManager.Install` 使用临时受管库和临时 Claude 根，Codex 根固定为本机 `~/.codex`。真实建立了：

```text
~/.codex/skills/spark-job-diagnose
  -> /var/folders/.../agent-packages/packages/business-ad-w11c/spark-job-diagnose/verify-20261207/skills/spark-job-diagnose
```

验证结果：

- Codex 宿主状态为 `ready`，scope 为 `user`，根为 `/Users/aeatho/.codex`。
- skill 组件状态为 `available`，状态原因指向 `~/.codex/skills/spark-job-diagnose`。
- 通过链接读取 `SKILL.md` 成功，内容非空。
- `SKILL.md` SHA-256 为 `d24e1e727419cffb28b389141fa26048789e668502acf3b6f041e39d7fb39831`。
- 验证程序 unlink 后再次 `Lstat` 得到 `os.ErrNotExist`，输出中 `removed=true`。
- 验证结束后再次检查 `~/.codex/skills/spark-job-diagnose`，链接不存在。

## commands/agents 分类

验证程序额外只读解析了两个真实包：

- `business-ad/plugins/fugue-be`：3 个 agent 的 Codex 状态为 `unsupported`。
- `business-ad/plugins/business-cli`：1 个 command 的 Codex 状态为 `unsupported`。

这些组件没有创建 Codex 宿主文件或链接。

## 文件

- `engine/internal/extensions/agentpkg.go`
- `engine/internal/extensions/agentpkg_claude.go`
- `engine/internal/extensions/agentpkg_codex.go`
- `work/market/w11c/verify.md`
- `work/market/w11c/verify-agentpkg/go.mod`
- `work/market/w11c/verify-agentpkg/go.sum`
- `work/market/w11c/verify-agentpkg/main.go`
- `work/market/w11c/verify-agentpkg/result.json`

本次未 commit，未启动或停止 Engine，未操作设备，未运行 Codex CLI 任务，未验证 Claude。
