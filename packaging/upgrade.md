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
The macOS runtime includes two signed HarmonyOS executor HAPs. Generate a development
signing configuration in DevEco Studio and save its `build-profile.json5` as
`~/.vilox/build/harmony-signing.json`, or set `VILOX_HARMONY_SIGNING_PROFILE` to an external
file. The `default` product must select the signing configuration. Packaging injects the
profile into its temporary build directory.

```sh
python3 packaging/plugin.py build --output .checks/plugin-candidate --unsigned --without-ios-physical
python3 packaging/plugin.py verify --plugin .checks/plugin-candidate/plugin
```

`--output` selects the candidate directory. A new build replaces the previous candidate
at that path. The candidate includes the CLI and Engine in `runtime/bin/`, browser files
in `runtime/web/`, Node, the Worker, device executors, and the file inventory.
The example builds an iOS Simulator executor. For a physical iOS executor, build with
`--sign-identity` and, if needed, `--runner-profile` in place of `--unsigned --without-ios-physical`.
`verify` checks the payload files, signing selection, CLI version, and MCP discovery over stdio.

## Physical device executor signing

Both physical executors are signed at build time on the machine that runs packaging, and
Apple/HarmonyOS private keys never leave that machine or enter the payload, the repository,
or any upload.

- **HarmonyOS**: the two executor HAPs are signed by the DevEco signing configuration above.
  Because the same operator certificate signs every build, covering-install over an existing
  same-identity bundle succeeds. A bundle installed under a *different* signing identity is
  rejected by the system; `device prepare` then fails with `HARMONY_HAP_INSTALL_REJECTED`
  rather than silently uninstalling, since uninstalling discards user-granted trust and
  permissions. Removal is always an explicit user decision.
- **iOS**: the physical Runner is signed at build time with `--sign-identity` and the
  development provisioning profile. On the operator's own machine that signature already
  uses the operator's certificate, so preparation leaves it untouched. Preparation re-signs
  one frozen copy locally only when the payload's signer certificate does not match the
  configured identity — a payload shared from CI, a different Mac, or a different Apple
  account. The original payload artifact is never modified. Local re-signing material lives
  in `~/.vilox/device-signing.json`; see `docs/devices.md` for the exact format and the
  specific `IOS_SIGNING_*` failure codes.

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
  --version 0.0.1 --tag v0.0.1 \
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
  and OpenHarmony native compilers, plus OpenHarmony SDK 26 under `.toolchains/ohos-sdk-26`.
- The `VILOX_HARMONY_SIGNING_PROFILE` secret containing the DevEco profile as JSON, with
  its referenced certificate, provisioning profile, and keystore available on the runner.

The workflow downloads the Vilox Gradle and Node versions recorded in `packaging/`.
The scrcpy build uses the separate Gradle wrapper pinned by the upstream scrcpy source.
The candidate includes Android, both signed HarmonyOS HAPs, and the iOS Simulator
executor. Physical iOS execution requires a separately built Apple-signed candidate.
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
