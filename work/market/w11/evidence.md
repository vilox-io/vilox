# W11 收口三件 · 端到端证据

日期：2026-12-07（America/Los_Angeles）
施工区：`vilox-market` worktree，分支 `feature/market`。未操作主仓，未操作设备。

## 1. 本地插件目录发布

真实打通，不是编译级。

输入：`/tmp/local-plugin-test`（plugin.json/main.go/go.mod/vendor/modules.txt）

链路：

```text
catalog.plan(action=publish, publishLocalPath=/tmp/local-plugin-test)
  → 预览文件仅 4 个源文件
  → catalog.apply
  → push 到 cm-mobile/vilox-plugins main
```

证据：

- 预览文件清单：`local-test-plugin/go.mod`、`main.go`、`plugin.json`、`vendor/modules.txt`
- 发布结果：`commit 0b579d45e3e0ac472f47d638497a7b3e7fc12880`，`status merged`
- GitLab 反查：`cm-mobile/vilox-plugins` 该 commit 存在，作者/提交人都是 `席强 <xiqiang@bilibili.com>`
- GitLab tree 反查：`local-test-plugin/` 只有源码与 vendor 清单，无二进制

本次修掉的真实 bug：发布前编译检查曾把 `go build` 产物留在源目录，污染发布文件清单。已改为输出到临时目录。

## 2. vilox-assets inline 资源挂载与统一 context 读取

真实打通，不是只写状态。

输入：`hello-asset` inline 资源：

```json
{"rules": []}
```

链路：

```text
catalog.apply(bindings=[hello-asset])
  → resources.Mount 物化 inline content
  → <state>/workspaces/<workspace>/resources/hello-asset/content.json
  → context.sources 可见 mounted 资源
  → context.read 读取 hello-asset:content.json
```

证据：

- 物化文件存在：`/tmp/vilox-market-w9-1796640175/state/workspaces/workspace_caef93dfd4a3dc076aa58a93aff869d7/resources/hello-asset/content.json`
- 文件内容：`{\n    "rules": []\n  }`
- `context.sources` 返回 `hello-asset`，`commit = sha256:e49b375147e0a2f98d12ae10137398a54c27476a08901d01d07edc56eec9e8a5`
- `context.read` 返回同一 body 与同一 revision

digest 语义澄清：

- catalog entry revision `sha256:c3c9...fd9e` 是 `hello-asset/asset.json` 整个描述符文件 digest
- binding resolvedRevision `sha256:e49b...e8a5` 是 `content` 原始片段 digest
- 二者不是同一层语义，不能混用

本次补上的真实缺口：

- `context.sources` 原来只读插件源，不合并工作区 mounted resources
- `context.read` 原来默认把 `master` 传给 inline resource，导致统一读取路径实际读不出已挂载 inline 资源

## 3. Codex skill 宿主适配

两层证据都有了。

### 安装器结构验证

W11c 已验证：

- `~/.codex/skills/spark-job-diagnose` 可建成 symlink
- `SKILL.md` 可读
- digest：`d24e1e727419cffb28b389141fa26048789e668502acf3b6f041e39d7fb39831`

### Codex 真实消费验证

手工复现同一 symlink 后执行：

```text
codex exec --json --ephemeral --skip-git-repo-check -s read-only -C /tmp \
  'Use the spark-job-diagnose skill ... read ~/.codex/skills/spark-job-diagnose/SKILL.md ...'
```

CLI 事件证据：

- 真实执行命令：`cat ~/.codex/skills/spark-job-diagnose/SKILL.md`
- 最终输出：`SPARK_JOB_SKILL_CONSUMED d24e1e727419cffb28b389141fa26048789e668502acf3b6f041e39d7fb39831`

验证结束后临时 symlink 已删除。

结论：skill direct adaptation 对 Codex 不止“链接存在”，而是宿主运行时确实能读到。

## 编译与契约

全部通过：

- `engine/`：`go build ./...` + `go vet ./...` exit 0
- `extensions/bilibili/`：`go build ./...` + `go vet ./...` exit 0
- `contracts/`：`python3 contracts/generate.py --check` exit 0，hash `cdbc391f0fe84becc917052ade4a7b05f200bb7a5b399f05ee6564c42658b847`
- `studio/`：`npm run build` exit 0（含 chunk size 警告，不影响构建成功）

## 路径事实：插件到底装到哪

当前实现不是放到 `~/.vilox` 下。

真实路径语义：

- 默认 Engine state 根：`~/Library/Application Support/dev.vilox.studio`
- 插件安装产物：`<state>/plugins/packages/<id>/<version>/`
- Go 编译缓存：`<state>/plugin-build-cache/`
- 默认工作区根：`~/.vilox/local`
- bilibili 私有配置/缓存： `~/.vilox/bilibili/...`

所以：

- `~/.vilox` 不是统一插件安装根
- `~/.vilox/local` 是默认工作区，不是插件包安装目录
- 是否把统一安装根迁到 `~/.vilox` 是产品路径决策，当前代码没有这么做

## 仍需你决策或知晓的边界

- `catalog.check` 现在对 `hello-plugin` 报 `update`，因为 vilox-plugins 仓新增 `local-test-plugin` 后整体扫描内容已变化；这符合“有更新”语义，不是错误。
- skill 的 Codex 适配只覆盖 `skill` 组件；上游包里的 `command`/`agent` 在 Codex 宿主没有对应概念，状态如实是 `unsupported`。
- 全部改动仍未 commit，按你的纪律等你审。
