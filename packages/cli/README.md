# @vela/cli

A headless entry point to `@vela/device` and `@vela/wright`. The desktop workbench is not required. The SDK and deterministic test runner do not use a model.

The Vela product requires OOPS (`ad-cyborg-oops@personal`) installed and enabled in the selected coding host. OOPS can be used without Vela. Commands check the host's installed plugin inventory before device or test operations; root help remains available without OOPS. The host defaults to Codex (`MTEST_CODEX_PATH` can select its executable). External Claude Code callers must set `VELA_OOPS_HOST=claude` (`VELA_CLAUDE_PATH` selects its executable); there is no cross-host fallback. This installation check does not invoke a workflow or grant source-edit permission. Internal Device/Wright libraries remain reusable execution components.

```
vela devices
vela device doctor --platform android
vela device open dev.vela.demo -d SERIAL
vela device snapshot
vela device webview list
vela device webview inspect --target TARGET_ID
vela device mcp
vela case validate suite.json
vela test suite.json --devices SERIAL1,SERIAL2
```

MCP uses STDIO (`vela device mcp`). JSON is the default CLI output. Device changes are serialized per device and use the same machine-wide lease as SDK/MCP clients. Install the three version-matched local tarballs together; publishing is separate and is not performed by this repository's package scripts. Android requires authorized ADB and Vela Run. iOS simulator products may be bundled; physical iOS requires a local signed runner; `VELA_DEVICE_ASSETS` selects your native build asset root. Model strategies are injected through the Wright API; this minimal CLI does not silently select an external service.

Android WebView list/inspect/click/fill use the same owned session and receipts as SDK/MCP. Mutations require an explicit target, exact observed page URL and unique CSS selector; unknown outcomes are not replayed. Inspect completeness applies to its declared elementQuery inventory, with an explicit total count and a 1000-node return limit. iOS/Harmony WebView and arbitrary evaluation/navigation are not implemented. See the version-matched @vela/device README for flags, typed SDK examples and recovery semantics.


App files use `vela device files prepare|release|list|read|mkdir|remove|pending|outcome|ack`. Mutations require `--mutation-id mutation_<32 lowercase hex>`, `--path`, `--timeout` (100–10000ms) and explicit `--parents true|false` for mkdir or `--recursive true|false` for remove. Pending/outcome are readonly inspection; outcome takes only the mutation ID and session options. Unknown effects are never replayed: inspect them, then explicitly acknowledge verified resource revocation with `ack --mutation-id ID --accept-unknown true`. The original unknown remains recorded. Recovery obtains a fresh observation without replay. Full pull/push is not public yet.
