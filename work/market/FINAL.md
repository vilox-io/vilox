# Vilox 市场 · 最终验收（feature/market）

日期 2026-12-07。所有改动在 `feature/market` 分支未 commit，等待主线程审后提交。
主仓 `/vilox` 未动一根汗毛（另一个对话在验收），gradair 在独立工作树 `vilox-gradair` 交付。全程未操作任何设备。

## 最终编译证据

| 检查 | 结果 |
| --- | --- |
| `python3 contracts/generate.py --check` | exit 0（20 契约文件，hash 8fcab4a9）|
| `engine/` go build ./... + go vet ./... | exit 0 |
| `engine/` gofmt -l ./internal ./cmd | 无输出 |
| `extensions/bilibili/` go build + go vet | exit 0 |
| `studio/` npm run -s check | exit 0 |
| `vilox-gradair` 独立树 go build | exit 0 |

## 端到端真实验证（非编译，真实跑通）

下列每条都有 commit sha / API 响应 / 文件落位证据，散见 work/market/w1-w7 的 evidence.md。

- **甲发布 → 乙安装 → 查新**：vilox-cases 发布 case，干净工作区装上，case.list 发现；上游改动后 catalog.check 报 update，同仓无关提交不误报
- **Case 发布收本地实时编辑**：工作区改完即发布，publishResult.status=merged
- **混用同计划**：case install + agentpkg install + case publish 一次 apply 各落对位置，publishResult 不丢
- **Case 升级闭环**：上游更新→check update→apply 文件更新→check current；本地有编辑时正确报冲突不覆盖（带三方摘要）
- **resourceInputs 注入**：bapis proto 真实编译成 733 字节描述符、注入 grpc.decode，真解码出 `{"message":"hello"}`；按修订缓存，移走编译器仍命中缓存
- **agentpkg 上游包**：llmwiki/business-cli 真装、跨 revision 升级、跨工作区共享、依赖三态检测、Claude Code 投射链接落位
- **catalog.plan 分流**：上游 Agent 包与 vilox 原生包正确分流，混用无冲突
- **catalog.get 工作区感知**：Workspace A/B 各返回自己 revision，不带 workspace 回退目录最新

## 三个独立 vilox 插件（T09-11 拆出）

- `vilox-bilibili-ad`：广告上报校验（3 操作）
- `vilox-bilibili-protocol`：协议解码（14 操作，含 resourceInputs schema 声明）
- `vilox-bilibili-buildsource`：构建定位（7 操作，resolve.app 驱动 follow-build）

TAPD/Fawkes/知了不在 vilox 仓，作为上游 skill 包在 personal/business-ad 市场仓，从市场按需安装。

## 架构模型（答用户问）

文件一份（本机共享下载），选择多份（工作区独立选版本/启停）。catalog.get 带 workspaceId 返回本工作区实际版本——W7 修复了此前串版本的缺陷。

## 规模

- 58 个文件改动/新增。Go 25、Studio 8、契约 7
- 新增 Engine 包：casepkg、publish、resources、resourceinjection、agentpkg(extensions)
- 新增 3 插件 cmd + manifest、3 个 API 编排文件、Studio 市场五 tab
- work/market 20 份线程文档（t01-t15、w1-w7、THREADING/INTEGRATION/FINAL）

## 诚实边界（仍未覆盖，非缺陷而是范围）

- **skill 被 Agent 宿主实际调用执行任务**：vilox 完成了 skill 的安装/链接/依赖检测/更新管理，但「Claude Code 真跑一次 skill」未验证——需真驱动 Agent，超出本机范围
- **设备端到端**：本轮明确不做（用户指示）。是产品整体验收，非市场功能必需
- **merge-request-required 特殊仓**：只用 xiqiang 测试仓（可直推）验证过，受保护仓走 MR 路径编译过但未真实验
- **本地 diff 未逐行二审**：我审了编译、接口契约、关键集成逻辑，但 58 个文件没逐行人工复查——提交前你可以过一遍核心 diff
- **worker/ npm check**：该目录 tsc 未安装，非验收必需项

## 提交建议

改动集中在 feature/market，逻辑上分四组可分别 commit：契约+生成物 / engine 后端 / bilibili 插件 / studio 前端。work/market 文档可选提交（验收证据）或排除。
