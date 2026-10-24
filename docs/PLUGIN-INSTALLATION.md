# Codex plugin installation

Changing this repository does not update the separately installed plugin. The
installed marketplace source, Codex cache, MCP command, runtime files and Engine
must be checked together. The product version and protocol version are separate.

The repository `.mcp.json` is a packaging template. `packaging/plugin.py` expands
it to an **absolute** executable path in the built or installed runtime. Neither
the installed command nor project selection depends on the caller's cwd or PATH.
A packaged plugin contains its Go CLI/Engine, pinned Node, worker dependencies,
phone preparation templates, native artifacts and observed license inventory.
No old Node service or previous Vilox data is imported.

## Build and verify

Run from the repository root, using a new output directory for every attempt:

```sh
python3 packaging/plugin.py build --output .checks/plugin-delivery-001
python3 packaging/plugin.py verify --plugin .checks/plugin-delivery-001/plugin
```

Before any Go, npm or native compilation, the plugin builder runs the canonical
`contracts/generate.py --check`. Stale or missing generated protocol/native
identity material rejects the build; the builder never regenerates it silently.
A rejected freshness check retains source-before/source-after and a
non-installable error receipt, without a successful build receipt.

The build copies Go and worker sources to its own build directory and never
replaces running `dist` binaries. It records the authoritative source tree
before and after compilation. Any concurrent source change makes the receipt
`source_changed_rebuild_required` and prevents installation. The artifact/source
hash and product version are compiled into `vilox version`. Native artifact
hashes are preserved in the runtime manifest. The Android APK must contain the
current native source/schema hashes in its DEX and the exact schema asset;
`aapt` verifies the actual Vilox Mobile and Vilox Demo package identities. The runtime
includes `native/vilox-demo.apk`, the iOS Vilox Demo project and a separate
Harmony Vilox Demo template. Packaging never grants native
qualification or a device/business verdict.

Packages that omit license text can receive a supplement only from the exact
version-tag URL and SHA256 pinned in `packaging/plugin_licenses.py`. The reusable
`supplement_license(name, version, cache)` returns verified bytes and provenance.
Unknown versions, unavailable sources and hash failures remain unresolved.

The runtime manifest also contains `pluginFiles`, binding all static plugin
material to that runtime: instructions, skill assets, plugin metadata, LICENSE,
NOTICE and any other actual plugin files. Verification rejects missing, changed
or extra files, non-canonical/escaping paths, duplicate JSON keys and symlinks
before executing the CLI or MCP. Only the exact `runtime` tree and two dynamic
files, `.mcp.json` and `.codex-plugin/installation.json`, are outside this static
inventory. The runtime has its own complete inventory; the two configurations
must match their full canonical structures, selected runtime path and manifest
hash. Extra MCP servers or arbitrary configuration fields are not exempt.
Plugins without this inventory require rebuilding; there is no old-manifest
fallback.

Verification also hashes all runtime files, rejects missing or unlisted files,
compares the bundled and selected runtime, and invokes the actual packaged MCP
from an unrelated temporary cwd. Initialization and the three bootstrap tools
must work even while the Engine is offline.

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
Preparation uses the same complete plugin verification before copying material;
it does not accept runtime bytes with unverified or stale plugin instructions.
Runtime-only verification of the Mac App still requires only its shared runtime,
not a second plugin directory inside the App.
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
DMG is `dist/Vilox-0.0.1-macos-arm64-candidate.dmg`. These commands neither install
an App/LaunchAgent nor start or stop an Engine, sign for Developer ID, notarize,
or mutate development accounts. iOS/Harmony source templates are material,
not evidence of signed physical-device qualification. A source change requires a
new plugin build and a new Studio receipt directory.

## Local Apple development signing

When explicitly authorized, pass the same installed certificate identity to both
builders with `--sign-identity IDENTITY`. The plugin signs its Go programs before
hashing the runtime; Studio signs only the outer App after checking that its local
programs match that signing identity. The runtime remains byte-identical between
the plugin and Mac App. Local verification also accepts `--sign-identity` for its
newly built `dist` programs; never rebuild or sign a running Engine in place.

`packaging/local_signing.py --identity IDENTITY --binaries CANDIDATE_DIRECTORY`
signs idle standalone candidates. Studio, Engine and CLI share the certificate-backed
`dev.vilox.studio` designated identity. Vilox no longer stores local secrets in
Keychain or requests Keychain-item access during normal execution. No certificate
is selected automatically, no Keychain access list is rewritten and no private
key is exported. These commands
do not register App IDs, change developer accounts or perform notarization.

There is no post-build command that re-signs the embedded runtime. Re-signing
Node or a native Worker dependency changes its execution identity as well as the
outer payload inventory; rewriting just the App's manifest cannot repair that
identity or preserve the selected plugin's bytes. The obsolete in-place release
signer has been removed. Developer ID distribution and notarization remain
unimplemented and require separate authorization and a pipeline that signs all
runtime code before freezing both canonical manifests. A local development
candidate is never reported as notarized or ready for public distribution.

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

Both installation actions call the bundled `vilox engine install --runtime DIR`.
Go alone publishes the common payload; Python does not maintain another registry
or create a LaunchAgent. Installation does not start the Engine.

The installer preserves the preceding plugin source in a timestamped sibling
backup. The separate explicit `install-cli` action also preserves the previous
CLI wrapper before atomically selecting the same new runtime. Go installs the verified runtime under
`~/Library/Application Support/dev.vilox.runtime/versions/<version>-<installationId>/`
for the real OS user, independently of `$HOME`, App bundles and plugin caches.
Payload files are read only; `active.json` selects the installed manifest.
The MCP command and CLI wrapper select that managed copy. The small build and installation manifests select an installed copy for reuse;
startup does not hash the full runtime. A different payload requires a stopped Engine and confirmed
closure; a missing process lock alone does not establish closure. Codex's supported `plugin add`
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

## Common startup and exit

Mac calls its bundled CLI's `engine start --runtime DIR`. A downloaded plugin
starts `vilox mcp --runtime DIR`; only its first actual Engine tool call installs
and starts/reuses the common runtime. `initialize`, `tools/list`, `resources/list`
and EOF do not install/start it, including with an explicit workspace. The
installer-generated plugin points to the managed copy, so it continues working
when the original build directory or marketplace cache changes.

Terminal-only use needs neither the Mac App nor global Node/npm. Run
`/absolute/runtime/bin/vilox engine install --runtime /absolute/runtime` first.
The JSON result names the installed manifest; invoke its sibling `bin/vilox` by
absolute path, or use the `install-cli` action above to provide a PATH wrapper:

```sh
vilox engine start
vilox engine status
vilox web open
vilox engine stop --wait
```

Ordinary domain commands start/reuse the same Engine; status and stop do not
start one. The bootstrap lock serializes installation and startup across entries.
macOS startup dynamically submits a one-shot user launchd job; it does not install
a login startup item or enable automatic restart. No entry uses a fixed Web port. `web open` uses the
exact registered loopback URL and the same React assets as Mac.

The Engine stays running until explicitly stopped; clients need no lifecycle
heartbeat. CLI return, MCP EOF and App exit do not stop the Engine or cancel
submitted work. Explicit stop does not cause the
App to relaunch it automatically. Busy shutdown, unknown input and recovery keep
their original records; no launcher kills or replays them on a timeout.

Updating a different payload requires normal shutdown and confirmation of its
exit first. Runtime installation never deletes preceding versions, project data,
capture CA or model configuration. Removing a plugin source, CLI wrapper or Mac App does not
remove the shared runtime or store. Automatic runtime garbage collection and a
full uninstall command are not implemented; do not manually remove a version
while any entry or active work may still use it. See [upgrade](../packaging/upgrade.md).

Source and isolated tests of these paths are separate from actual packaged Mac,
Web and Codex startup acceptance. A material-copy test is not device, signing or
model acceptance.

## First project selection

MCP initialization is independent of Engine readiness. An unbound connection
exposes bootstrap reads/selection and store-level device/App management:

- `vilox_studio_status` with `{"params":{}}`.
- `vilox_workspace_list` with `{"params":{}}`.
- `vilox_workspace_select` with `{"workspaceId":"the-exact-host-workspace-id"}`.
- Device inventory, readiness and App operations from the generated operation
  catalog, without a test project or UI executor. Interactive recovery stays in CLI/Mac.

The calling agent matches the user's intended App/project before selecting. It
must ask if that intent is ambiguous. No project is inferred from cwd. A denied
or unavailable selection returns the Host's actual error; it does not choose a
replacement. An explicit CLI `--workspace` or `VILOX_WORKSPACE` is a fixed scope.

On successful selection, the Engine delegates a single-project connection and
MCP announces changed tool/resource lists. The canonical `mcpPolicy` metadata
governs discovery and RPC admission: `mcp.device` enables native control and
preparation; `mcp.network` enables independent capture/Mock; `mcp.run` enables
authoring/collection/try, run start/cancel and intelligent verification.
`mcp.freeze` separately enables accepting a fixed version. All mutation domains
default to disabled; reads default to allowed. Internal delegation/worker calls
and Engine shutdown are not MCP tools. Other interactive human actions remain
in Mac/CLI. The Engine enforces current policy on every call, including existing
connections after revocation. New grants require a new connection. This
connection cannot switch projects or supply another workspace ID. Create a new
MCP connection for another project. Human operations remain in Desktop or an
interactive CLI, and unavailable native input remains unavailable.

The packaging format follows the official
[OpenAI plugin documentation](https://developers.openai.com/plugins/build/plugins).
Local installation/cache behavior is verified with the installed Codex CLI,
not inferred from a version string in repository metadata.
