# Runtime installation and updates

The CLI, MCP server, and browser UI share the runtime registry for the current OS user.

## Install from GitHub Releases

The release installer targets Apple silicon Macs and requires OpenSSL 3 or newer on `PATH`.

```sh
brew install openssl@3
export PATH="$(brew --prefix openssl@3)/bin:$PATH"
curl -fsSL https://raw.githubusercontent.com/vilox-io/vilox/main/scripts/install.sh | sh
```

Use `VILOX_VERSION` to select a specific release or `VILOX_BIN` to set the CLI destination
directory. The defaults are the latest stable release and `$HOME/.local/bin`.
The installer verifies `SHA256SUMS.sig` using the public key pinned in the script and checks
the archive against the signed SHA-256 digest before extracting or running it. Use a trusted
copy of the installer because it supplies the public key for the first install.

Run `vilox web open` to open Studio. `vilox update` verifies and selects a newer managed
runtime. The installer places a standalone CLI on `PATH`. Rerun it when you need to replace
that CLI with a build matching a newer runtime's contract.

## Build and verify a local candidate

Building produces a local candidate. Starting the Engine is a separate operator action.
Prepare the toolchains, platform SDKs, and scrcpy server listed in the repository README.
The macOS runtime includes both unsigned HarmonyOS executor HAPs and the unsigned
physical iOS Runner. No signing material of any kind is a build input: device
preparation signs executors locally on the machine that runs the engine, with the
device owner's own development material (see `docs/devices.md`).

```sh
python3 packaging/plugin.py build --output .checks/plugin-candidate --unsigned
python3 packaging/plugin.py verify --plugin .checks/plugin-candidate/plugin
```

`--output` selects the candidate directory. A new build replaces the previous candidate
at that path. The candidate includes the CLI and Engine in `runtime/bin/`, browser files
in `runtime/web/`, Node, the Worker, device executors, and the file inventory.
The candidate includes the iOS Simulator executor, the unsigned physical iOS Runner,
and both unsigned HarmonyOS HAPs. `--without-ios-physical` omits the physical Runner
explicitly when only simulators are needed.
`verify` checks the payload files, signing selection, CLI version, and MCP discovery over stdio.

## Physical device executor signing

Both physical executors ship unsigned. Device preparation signs them locally on the
machine that runs the engine, with the device owner's own development material —
Apple/HarmonyOS private keys never leave that machine or enter the payload, the
repository, or any upload.

- **HarmonyOS**: the two executor HAPs are signed per preparation through
  `hap-sign-tool sign-app` with the operator's DevEco debug material from
  `~/.vilox/device-signing.json` (plaintext or DevEco-encrypted passwords, both
  documented in `docs/devices.md`). The signing invocation uses the tool's documented
  non-interactive command-line mode; its process-list exposure boundary is documented
  there as well. Covering-install over a bundle signed with the same identity
  succeeds; a bundle installed under a *different* signing identity is rejected by
  the system, and `device prepare` then fails with `HARMONY_HAP_INSTALL_REJECTED`
  rather than silently uninstalling, since uninstalling discards user-granted trust
  and permissions. Removal is always an explicit user decision.
- **iOS**: the physical Runner is unsigned in the payload. Preparation re-signs one
  frozen copy with the operator's Apple development identity and exact-App-ID
  development profile through the packaged `brand-runner.py`; the original payload
  artifact is never modified. Signing material lives in `~/.vilox/device-signing.json`;
  see `docs/devices.md` for the exact format and the specific `IOS_SIGNING_*` failure
  codes.

## Install and update a local candidate

- For a first install, run `bin/vilox engine install --runtime DIR` from the candidate
  payload. `DIR` is the runtime directory containing `manifest.json`. The Engine starts on demand.
- Run `vilox update --runtime DIR` with a locally built or independently verified payload.
  The local install path validates the manifest and file inventory. The CLI then publishes
  the runtime and tells a running Engine to reread `active.json`. A stopped Engine picks up
  the runtime at its next start.
- `packaging/plugin.py install` calls the Go installer and configures the plugin's MCP
  command to use the managed copy.
- `packaging/plugin.py install-cli` installs a managed runtime and generates a wrapper for
  its `bin/vilox`.

The Go installer owns the registry. It validates the manifest, copies the candidate into
`versions/<version>-<installationId>/`, and publishes `active.json` atomically. Missing
components, conflicting entry points, and protocol mismatches fail the install.

## Migrate a development runtime

An existing runtime that was signed with a development certificate cannot be replaced by
an unsigned or differently signed release. The installer deliberately refuses that swap so
macOS privacy permissions cannot silently move to another code identity. The public
installer reports `RUNTIME_SIGNING_IDENTITY_CHANGED` and leaves the existing runtime
untouched.

For a machine that only needs a development build replaced, back it up and move it aside,
then run the release installer again:

```sh
runtime="$HOME/Library/Application Support/dev.vilox.runtime"
mv "$runtime" "$runtime.backup-$(date +%Y%m%d-%H%M%S)"
curl -fsSL https://raw.githubusercontent.com/vilox-io/vilox/main/scripts/install.sh | sh
```

Do not move `$HOME/Library/Application Support/dev.vilox.studio`; it contains workspace
registrations, session state, and model settings. Workspace roots are separate directories
chosen by the user and contain their own `runs/`, cases, mocks, and evidence. macOS privacy
grants are stored by the system and are not restored by copying runtime files; approve the
Vilox prompts again after the migration.

## Publish a GitHub release

The updater reads `update.json` from
`https://github.com/vilox-io/vilox/releases/latest/download/update.json`. Its `asset`
points to `vilox-<version>-darwin-arm64.tar.gz` in the same release. The updater and first
install use the same Ed25519 signature over `vilox release <version>\n` followed by the exact
`SHA256SUMS` bytes. `update.json` carries the checksum text in `signed.sums` and the base64
encoding of `SHA256SUMS.sig` in `signed.sig`.

Supply the private key through the `VILOX_RELEASE_SIGNING_KEY` repository secret. The
workflow checks its public key against both `scripts/install.sh` and
`engine/internal/selfupdate/signed.go`. Plan a trust transition for existing installations
before rotating the key, since their CLI binaries have the previous key pinned.

To generate release assets locally, use a built runtime payload and a private key with
mode `0600` stored outside the repository.

```sh
go run packaging/release_sign.go keygen --output ~/vilox-release-signing-key.pem
python3 packaging/release.py public-key --key ~/vilox-release-signing-key.pem
python3 packaging/release.py sign \
  --runtime .checks/plugin-candidate/plugin/runtime \
  --version <version> --tag v<version> \
  --output dist/release \
  --signing-key ~/vilox-release-signing-key.pem
```

The workflow runs on `v*` tags that match the version in `.codex-plugin/plugin.json`.
Python, Go, Node, and the source checks can run on the GitHub-hosted `macos-15` image, as
they do in CI. The complete payload uses a self-hosted Apple silicon Mac labeled
`vilox-release`. Provision it with:

- Xcode with the iOS Simulator SDK, Android Platform 36 and Build Tools 36.0.0, Android
  Platform Tools, JDK 17, and `gh` on `PATH`.
- DevEco Studio at `/Applications/DevEco-Studio.app`, including its bundled Node, Hvigor,
  and OpenHarmony native compilers. Provide one OpenHarmony SDK through `OHOS_BASE_SDK_HOME`
  or a locally installed SDK; the repository-local `.toolchains/ohos-sdk-26` is only the
  fallback used when no usable SDK is already present.

The workflow downloads the Vilox Gradle and Node versions recorded in `packaging/`.
The scrcpy build uses the separate Gradle wrapper pinned by the upstream scrcpy source.
The candidate includes Android, both unsigned HarmonyOS HAPs, the iOS Simulator
executor, and the unsigned physical iOS Runner. Every physical executor is signed
locally at device preparation, so no signing secret of any platform is a release
input — the release runner needs no Apple or HarmonyOS signing material at all.
The workflow uploads the archive, `SHA256SUMS`, `SHA256SUMS.sig`, and `update.json`
to the same GitHub release. It publishes pre-release versions as GitHub pre-releases.

Before changing the runtime for a running Engine, inspect it with `vilox engine status`.
Use `vilox engine stop --drain --wait` when you need to wait for its work to finish.

## Remove an installation

There is no automatic data deletion command. Stop Vilox first and check for another
installed CLI or plugin entry point before removing anything. The default local locations
are:

| Location | Contents | Safe action |
| --- | --- | --- |
| `$HOME/.local/bin/vilox` or `$VILOX_BIN/vilox` | Standalone CLI installed by the bootstrap script | Remove the CLI entry point |
| `$HOME/Library/Application Support/dev.vilox.runtime` | Managed runtime versions, `active.json`, runtime locks, and the capture CA material | Remove only after confirming no installed CLI or Engine uses it |
| `$HOME/Library/Application Support/dev.vilox.studio` | Workspace registry, sessions, model configuration, and Engine state | Preserve unless you intentionally want to remove local user state |
| User-selected workspace roots | Cases, `runs/`, mocks, exported evidence, and workspace-specific files | Preserve or archive; deleting these removes user data |
| `$HOME/Library/LaunchAgents/dev.vilox.serve.plist` | Optional login service registration | Remove with `vilox service uninstall` when registered |

macOS Privacy & Security permissions are not files under these directories. Remove or
re-grant them in System Settings when changing a runtime's signing identity.

Treat workspace data, run evidence, and the capture CA as local sensitive data. Do not
remove a shared directory until every workspace and active Engine process has been checked.
