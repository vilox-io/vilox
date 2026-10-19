# Codex plugin installation

Changing this repository does not update the separately installed plugin. The
installed marketplace source, Codex cache, MCP command, runtime files and Host
must be checked together. The product version and protocol version are separate.

The repository `.mcp.json` is a packaging template. `packaging/plugin.py` expands
it to an **absolute** executable path in the built or installed runtime. Neither
the installed command nor project selection depends on the caller's cwd or PATH.
A packaged plugin contains its Go CLI/Host, pinned Node, worker dependencies,
phone preparation templates, native artifacts and observed license inventory.
No old Node service or previous Vilox data is imported.

## Build and verify

Run from the repository root, using a new output directory for every attempt:

```sh
python3 packaging/plugin.py build --output .checks/plugin-delivery-001
python3 packaging/plugin.py verify --plugin .checks/plugin-delivery-001/plugin
```

The build copies Go and worker sources to its own build directory and never
replaces running `dist` binaries. It records the authoritative source tree
before and after compilation. Any concurrent source change makes the receipt
`source_changed_rebuild_required` and prevents installation. The artifact/source
hash and product version are compiled into `vilox version`. Native artifact
hashes are preserved in the runtime manifest. The Android APK must contain the
current native source/schema hashes in its DEX and the exact schema asset;
`aapt` verifies the actual Run and fixture package identities. The runtime
includes `native/vilox-fixture.apk`, the iOS fixture project and a separate
Harmony fixture template. Packaging never grants native
qualification or a device/business verdict.

Packages that omit license text can receive a supplement only from the exact
version-tag URL and SHA256 pinned in `packaging/plugin_licenses.py`. The reusable
`supplement_license(name, version, cache)` returns verified bytes and provenance.
Unknown versions, unavailable sources and hash failures remain unresolved.

Verification hashes all runtime files, rejects missing or unlisted files,
compares the bundled and selected runtime, and invokes the actual packaged MCP
from an unrelated temporary cwd. Initialization and the three bootstrap tools
must work even while the Host is offline.

## Build the Studio candidate from the same runtime

After the final source freeze and Android APK build, the plugin above is the
single runtime compilation/materialization entry point. Use an **absolute**
plugin path to prepare or build Studio; neither command recompiles the runtime,
prunes it, or rewrites its manifest:

```sh
# Optional standalone material verification/copy; build.py performs it as well.
python3 packaging/prepare.py --plugin "$PWD/.checks/plugin-delivery-001/plugin"
python3 packaging/build.py --plugin "$PWD/.checks/plugin-delivery-001/plugin" \
  --output .checks/desktop-delivery-001
```

The selected plugin's source hash must equal the current authoritative source.
The compiled CLI version/source/protocol/schema and every payload file are
verified before the byte-identical runtime is promoted into Tauri resources.
A failed copy or changed source preserves the previous generated payload.
Read-only immutable material remains read only at its source; only owned
packaging scratch/generated directory permissions permit atomic promotion and
cleanup.

The candidate builder records source manifests before and after compilation and
refuses a changed source. The built `Vilox Studio.app` must contain exactly the
same runtime manifest and payload hashes as the selected plugin, and its actual
CLI must return the same identity. Full Studio/source notices live separately in
`Contents/Resources/compliance` and `dist/compliance`, outside the canonical
runtime manifest. Generated notice resources are excluded from source identity.

Studio is emitted at
`desktop/src-tauri/target/debug/bundle/macos/Vilox Studio.app`; its local candidate
DMG is `dist/Vilox-1.9.0-macos-arm64-candidate.dmg`. These commands neither install
an App/LaunchAgent nor start or stop an Engine, sign for Developer ID, notarize,
or mutate development accounts. iOS/Harmony source templates are material,
not evidence of signed physical-device qualification. A source change requires a
new plugin build and a new Studio receipt directory.

## Rust bridge unit checks versus an actual App bundle

The Rust unit tests deliberately use `desktop/src-tauri/tauri.unit.conf.json`:

```sh
mkdir -p .checks
node packaging/build-icons.mjs
TAURI_CONFIG="$(cat desktop/src-tauri/tauri.unit.conf.json)" \
  .toolchains/rust/bin/cargo test --locked --manifest-path desktop/src-tauri/Cargo.toml
```

The overlay disables bundling and replaces `bundle.resources` with an empty
array only for this command. The pinned Tauri build/code-generation crates both
read inline JSON from `TAURI_CONFIG` and apply JSON Merge Patch; an array replaces
the base resource map. `scripts/verify-local.py` and the macOS CI Rust test step
select this same unit config explicitly and generate the canonical icon inputs.
The four bridge/event tests can run
without generated runtime or notice directories; they do not prove App payload
availability, signing, installation or device execution.

Real `packaging/build.py --plugin ABSOLUTE_PATH` rejects any inherited
`TAURI_CONFIG` overlay and uses the base configuration, which still includes
both real runtime and complete notice resources. Missing material/manifest or
any differing bundled payload is still rejected. Never create empty runtime
folders or placeholder manifests to turn unit success into bundle acceptance.

## Publish the local plugin source and refresh Codex

Installation is an explicit local operation and does not start or stop services:

```sh
python3 packaging/plugin.py install \
  --plugin .checks/plugin-delivery-001/plugin \
  --destination "$HOME/plugins/vilox"
python3 packaging/plugin.py install-cli \
  --plugin "$HOME/plugins/vilox" \
  --destination "$HOME/bin/vilox"
codex plugin add vilox@vilox --json
codex plugin list --marketplace vilox --json
```

The installer preserves the preceding plugin source in a timestamped sibling
backup. The separate explicit `install-cli` action also preserves the previous
CLI wrapper before atomically selecting the same new runtime. It places the verified runtime under
`~/.local/share/vilox/runtime/<version>/<sourceTreeSha256>/`, makes it read only,
and expands `.mcp.json` to that exact runtime. Codex's supported `plugin add`
command updates its installation/cache; do not edit Codex databases or forge
cache version strings. Keep any previous runtime while an existing owner might
still use it. `marketplace upgrade` refreshes Git marketplaces and is not a
substitute for updating this local source and installed plugin.

Read back the actual source and cache manifests and MCP configuration, then run
`packaging/plugin.py verify` against both directories. Check that the compiled
CLI version/source hash equals the runtime manifest, and that no MCP command
still references an old Node entry. Existing chats may retain an already-open
MCP process until the plugin is reconnected or a new chat loads it. A file or
CLI cache readback alone does not prove the current settings page refreshed.
Do not restart Codex without the user's request.

## Start the matching Host after resolving its owner

The real-device Host has a single per-user owner, even with a different state
path. Resolve all owned pending resources and stop that exact current owner
before starting another one. Do not bypass the singleton, stop unrelated
processes, remove old state, or touch an existing 8899 proxy/CA.

Generate a reviewable LaunchAgent referring to the same immutable runtime:

```sh
python3 packaging/plugin.py service-plan \
  --plugin "$HOME/plugins/vilox" \
  --output .checks/plugin-delivery-001/dev.vilox.studio.plist
```

After reviewing the plan and confirming that the singleton is free, explicitly
install it as `~/Library/LaunchAgents/dev.vilox.studio.plist` and bootstrap it with
`launchctl`. Do not replace an existing LaunchAgent without resolving its owner.
The plan uses `~/Library/Application Support/dev.vilox.studio`, a private UDS and
Keychain credentials. It never points at a temporary physical-test state.
Read back the loaded LaunchAgent's exact executable/PID, hash its executable
against the manifest, and call the matching CLI's `status`. The status must show
the expected protocol/schema and actual Host state; retain its stdout/stderr and
source receipt. Absence of a PID or package is not native termination proof.

## First project selection

MCP initialization is independent of project/Host readiness. An unbound
connection exposes only:

- `studio_status` with `{"params":{}}`.
- `workspace_list` with `{"params":{}}`.
- `workspace_select` with `{"workspaceId":"the-exact-host-workspace-id"}`.

The calling agent matches the user's intended App/project before selecting. It
must ask if that intent is ambiguous. No project is inferred from cwd. A denied
or unavailable selection returns the Host's actual error; it does not choose a
replacement. An explicit CLI `--workspace` or `VILOX_WORKSPACE` is a fixed scope.

On successful selection, the Host delegates a single-project credential and the
MCP announces changed tool/resource lists. Read tools become available; the
Codex/MCP verification path is `verification.submit`, followed by
`verification.status` and `verification.report` with its returned verification
ID. Draft-only `case.planDraft` and `case.tryDraft` remain Studio/CLI internals
and are not exposed as MCP actions. An actions entry cannot grant a human
method or a different authorization scope. The Host
independently enforces the current policy on every call. This
connection cannot switch projects or supply another workspace ID. Create a new
MCP connection for another project. Human operations remain in Desktop or an
interactive CLI, and unavailable native input remains unavailable.

The packaging format follows the official
[OpenAI plugin documentation](https://developers.openai.com/plugins/build/plugins).
Local installation/cache behavior is verified with the installed Codex CLI,
not inferred from a version string in repository metadata.
