# Connect an AI model

[简体中文](connecting-ai-model.md)

An AI model connection lets Studio turn an exploration into a repeatable test.
Model settings belong to the current workspace. This guide describes the 0.6.9
workflow.

## Prerequisites

- A workspace with at least one configured application.
- A prepared simulator or physical device for exploration.
- Direct network access from the Mac running the Engine to the provider
  endpoint. Model requests do not use the macOS system proxy settings.
- An API key for the provider, or a workspace environment variable that stores
  the key.

## Configure a connection in Studio

1. Switch to the target workspace and open **设置 → AI 模型** (Settings → AI
   models).
2. Add a connection and choose a provider:
   - `openai` uses the OpenAI Responses API. Enter the API base URL, for example
     `https://api.openai.com/v1`; Vilox appends `/responses` unless the URL
     already contains it. An OpenAI-compatible service must implement the
     Responses API path. A chat-completions-only endpoint is not supported
     through this provider option.
   - `anthropic` uses the Anthropic Messages API. Enter the full `/messages`
     endpoint, for example `https://api.anthropic.com/v1/messages`. Vilox
     reads model capability metadata from the corresponding `/models/<model>`
     endpoint.
3. Enter the provider's exact model ID and an API key. You can either store the
   key with the workspace connection or reference a workspace environment
   variable by name. Stored keys are never returned; reads report only
   `apiKeySet`. Workspace exports exclude model connections and credentials.
4. Bind the model roles:
   - **Main / generate** plans and writes cases.
   - **Decide** chooses device actions during exploration.
   - **Vision** handles screenshots and visual checks.

   One image-capable connection can serve all three roles. A text-only model can
   serve generate and decide; bind a model that accepts images to vision before
   using screenshot verification.
5. Click **验证能力** (Verify capability). The probe sends real requests with
   public synthetic samples and may consume provider quota or tokens. It does
   not change your connections or bindings. Generate and decide are verified
   only if structured JSON succeeds. Vision is verified only when image input,
   visual text reading, and region grounding all pass.

## Configure with the CLI

Use the workspace ID returned by `vilox workspace list`. To avoid putting a
secret in shell history, create the workspace environment variable in Studio
(**设置 → 环境变量**) and reference its name, or store the key from the Studio
connection form.

Changing the provider or service URL clears the connection's credentials.
Enter the key or environment variable again after choosing the destination.
Changing only the model keeps the credentials.

Read `revision` with `model get` before editing. Pass that value as
`expectedRevision` on each write. The examples use 0 for a new workspace and
1 after creation. Use the returned revision and replace `CONNECTION_ID` with
the assigned ID. The first connection is automatically the main model.
After a conflict, read the settings again and review your edits.

```sh
vilox --workspace WORKSPACE_ID model get
vilox --workspace WORKSPACE_ID model set \
  --json '{"expectedRevision":0,"newConnection":true,"provider":"openai","baseUrl":"https://api.openai.com/v1","model":"YOUR_MODEL_ID","apiKeyEnv":"OPENAI_API_KEY"}'
vilox --workspace WORKSPACE_ID model set --json '{"expectedRevision":1,"bindGenerate":"CONNECTION_ID"}'
vilox --workspace WORKSPACE_ID model get
vilox --workspace WORKSPACE_ID model probe --connection-id CONNECTION_ID
```

Use `provider: "anthropic"` and a full `.../v1/messages` `baseUrl` for an
Anthropic connection. To bind another role, pass `"bindDecide"` or
`"bindVision"` with the target connection ID. Run `vilox help model set` for
the complete parameter list.

## Understand probe results

The probe reports `verified`, `unverified`, or `unavailable` for each
capability:

- `verified` means the synthetic request for that capability passed.
- `unverified` means the capability was not proven, including request errors,
  timeouts, or responses that did not satisfy the required JSON, image input,
  visual reading, or region-grounding checks.
- `unavailable` means the connection protocol does not support that role.

The probe records `model.call` usage for inspection. A successful probe proves
the connection and model behavior for the workspace; it does not run a device
action.

## Troubleshoot exploration failures

Start with **验证能力** or `model probe`. If the probe fails, fix the connection
before retrying exploration. If the probe passes but exploration still fails:

1. Confirm the role bindings. Exploration needs a working generate model and a
   decide model; screenshot checks need a verified vision model.
2. Read the error code in the conversation or run report and verify the
   connection, role bindings, and provider response.
3. For a provider error, check the model ID, endpoint path, API key, quota, and
   whether the machine can reach that host directly. macOS system proxy
   settings do not automatically apply to model traffic.
4. For structured-output, refusal, empty-response, or probe-mismatch errors,
   try a model that supports JSON output and, for vision, image input.
5. Re-run the probe after changing a connection, then retry from a fresh
   exploration message. Existing conversation history may retain the earlier
   failure.

## Related guides

- [Quickstart](quickstart.en.md) walks through installing the Lab example and
  the exploration-to-case flow.
- [Troubleshooting](troubleshooting.md) lists device, capture, and plugin error codes.
- [CLI and MCP](cli-and-mcp.md) documents workspace selection and command
  conventions.
