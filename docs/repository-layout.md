# Repository layout

Vilox is developed and released from this one repository. The directories below
are intentionally present; generated release payloads are built elsewhere.

| Path | Purpose |
| --- | --- |
| `.codex-plugin/plugin.json` | Package manifest and canonical version. Packaging, layout checks, installation, and the release workflow read it. Despite the name, it is not a private marketplace file. |
| `.mcp.json` | Default MCP server entry for a source tree. The packaging step rewrites it to the installed runtime path. |
| `skills/vilox/` | The `$vilox` skill and its references. The package manifest points here. |
| `AGENTS.md` | Repository rules for contributors using an AI coding host. It is not loaded by the Vilox runtime. |
| `CLAUDE.md` | Claude Code entry that points at `AGENTS.md`; no product code depends on it. |
| `sdk/`, `go.mod` | Public Go plugin SDK and root module. |
| `engine/` | Go Engine, CLI, MCP server, and shared contracts. |
| `worker/` | `@vilox/test` TypeScript case runtime. |
| `studio/` | Browser-based Studio frontend. |
| `github.com/vilox-io/vilox-device` | Separate Go module and matching native executor release. |
| `packaging/` | Runtime build, signing, installation, and release tooling. |
| `contracts/` | Source schema and checked-in generated protocol/API files. Edit the source schema, then run `python3 contracts/generate.py`. |
| `scripts/` | Maintainer and build scripts invoked by the Makefile, CI, or packaging. |
| `third_party/` | Pinned third-party source references and license material. |
| `docs/` | User guides, screenshots, and design records. |

`dist/`, `build/`, `.checks/`, `.toolchains/`, `work/`, and `node_modules/`
are local outputs or caches and are intentionally ignored.

[Vilox Lab](https://github.com/vilox-io/vilox-lab) maintains the reference apps, local backend and acceptance cases in a separate repository.
