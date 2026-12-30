# 连接 AI 模型

[English](connecting-ai-model.en.md)

AI 模型连接用于在 Studio 把一次探索整理成可重复运行的用例。模型设置按工作区保存。本文介绍 0.6.9 的配置流程。

## 前提

- 已有一个工作区，并至少配置了一个逻辑应用。
- 有一台已准备的模拟器或真机用于探索。
- 运行 Engine 的 Mac 能直接访问所选的模型服务地址。模型请求不读取 macOS 系统代理设置。
- 准备好供应方的 API Key，或用一个工作区环境变量保存它。

## 在 Studio 中配置连接

1. 切换到目标工作区，打开 **设置 → AI 模型**。
2. 添加连接并选择供应方：
   - `openai` 使用 OpenAI Responses API。填写 API 基础地址，例如 `https://api.openai.com/v1`；地址尚未包含 `/responses` 时，Vilox 会自动追加。兼容 OpenAI 的服务必须实现 Responses API 路径，仅支持 chat completions 的端点不能通过该选项使用。
   - `anthropic` 使用 Anthropic Messages API。填写完整的 `/messages` 地址，例如 `https://api.anthropic.com/v1/messages`。Vilox 从对应的 `/models/<model>` 地址读取模型能力信息。
3. 填写供应方提供的准确模型 ID 和 API Key。可以把密钥保存在当前工作区的连接里，也可以填写工作区环境变量的名称来引用它。已保存的密钥不会回显，读取时仅报告 `apiKeySet`。工作区导出不包含模型连接与凭据。
4. 绑定模型角色：
   - **主模型 / generate**：负责规划与编写用例。
   - **决策 / decide**：负责探索过程中的设备动作决策。
   - **视觉 / vision**：负责截图与视觉断言。

   支持图像输入的同一个连接可以承担三种角色。纯文本模型可以承担 generate 与 decide；使用截图验证前，请给 vision 绑定支持图像输入的模型。
5. 点击 **验证能力**。验证会用公开的合成样例发起真实请求，可能消耗供应方额度或 token；它不会修改连接或绑定。generate 与 decide 只有结构化 JSON 检查通过才显示 `verified`；vision 需要同时通过图像输入、图像文字读取和区域定位检查。

## 使用 CLI 配置

用 `vilox workspace list` 返回的 `workspaceId` 替换 `WORKSPACE_ID`。为避免把密钥写进 shell 历史，建议在 Studio 的 **设置 → 环境变量** 中创建并保存工作区变量，再按名称引用；也可以在 Studio 的连接表单中直接保存密钥。

更换供应方或服务地址会清除原凭据。选定新目标后，请重新填写密钥或环境变量名。只改模型会保留凭据。

编辑前先用 `model get` 读取 `revision`，每次写入都以编辑起点的值填写 `expectedRevision`。示例中空工作区从 0 开始，创建后为 1。请按实际返回的版本填写，并将 `CONNECTION_ID` 替换为服务端分配的 ID。首条连接自动成为主模型。出现冲突时请重新读取并核对修改。

```sh
vilox --workspace WORKSPACE_ID model get
vilox --workspace WORKSPACE_ID model set \
  --json '{"expectedRevision":0,"newConnection":true,"provider":"openai","baseUrl":"https://api.openai.com/v1","model":"YOUR_MODEL_ID","apiKeyEnv":"OPENAI_API_KEY"}'
vilox --workspace WORKSPACE_ID model set --json '{"expectedRevision":1,"bindGenerate":"CONNECTION_ID"}'
vilox --workspace WORKSPACE_ID model get
vilox --workspace WORKSPACE_ID model probe --connection-id CONNECTION_ID
```

使用 Anthropic 时把 `provider` 改为 `"anthropic"`，并把 `baseUrl` 设为完整的 `.../v1/messages` 地址。绑定其他角色时传入 `"bindDecide"` 或 `"bindVision"` 和目标连接 ID。完整参数见 `vilox help model set`。

## 理解验证结果

每种能力的结果为 `verified`、`unverified` 或 `unavailable`：

- `verified`：该项能力的合成请求通过。
- `unverified`：请求失败、超时，或服务有响应但没有满足结构化 JSON、图像输入、视觉读取或区域定位要求。
- `unavailable`：连接的协议不支持该角色。

验证会记录 `model.call` 用量供查看。验证通过只说明当前工作区的连接与模型能力可用，不会执行设备动作。

## 探索失败时怎么排查

先点 **验证能力** 或运行 `model probe`。验证不通过时，先修好连接再重试探索。验证通过但探索仍失败时：

1. 检查角色绑定。探索需要可用的 generate 与 decide 模型；截图检查需要已验证的 vision 模型。
2. 读取会话或运行报告中的错误码，核对连接、角色绑定和供应方响应。
3. 遇到供应方拒绝时，核对模型 ID、端点路径、API Key、余额或配额，并确认运行 Engine 的 Mac 能直接访问该域名；macOS 系统代理不会自动作用于模型请求。
4. 遇到结构化输出失败、拒绝回答、空响应或验证不匹配时，换用支持 JSON 输出的模型；视觉角色还需要支持图像输入。
5. 修改连接后重新验证，再新开会话或发送新的探索消息。旧会话历史里可能仍保留之前的失败上下文。

## 相关文档

- [快速入门](quickstart.md)完整演示安装 Lab 示例与“把探索变成用例”的流程。
- [常见问题与错误码](troubleshooting.md)列出设备、抓包和插件错误码。
- [CLI 和 MCP](cli-and-mcp.md)说明工作区选择与命令约定。
