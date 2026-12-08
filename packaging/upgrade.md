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

## Uninstall entry points

Remove the plugin or installed CLI to remove its entry point. Managed runtime versions,
workspaces, `runs/`, mocks, and the capture CA belong to their local data directories.
Check for active instances and other entry points before removing shared directories.
Treat workspace data, the capture CA, and run evidence as local sensitive data.
