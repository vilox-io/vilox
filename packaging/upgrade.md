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

The installer places a small launcher at `$VILOX_BIN/vilox` or `$HOME/.local/bin/vilox`.
Use that same absolute path as the MCP command with `["mcp"]` as its arguments. Keep
`VILOX_RUNTIME_ROOT` consistent between the installer, shell and MCP host if you override
the per-user registry. Run `vilox web open` to open Studio.

Run `vilox update` once to check the release feed, verify the signed download and
select it. Each subsequent CLI invocation and new MCP process reads the local
`active.json` and executes the selected runtime's `bin/vilox`. The launcher stays at
the same path across updates. Restart any MCP process that was open during the update
so the host loads the new tool catalog.

### Migrate a standalone CLI once

Installers shipped with v0.0.8 and v0.0.9 copied a standalone executable. Its
`vilox update` can select a new runtime while the old CLI and MCP still use the
previous schema. This causes `ENGINE_HANDSHAKE_FAILED` even when both report
protocol `2.0.0`. A new runtime cannot change the behavior of that old executable.

Check `command -v vilox` and `vilox version`. Choose an empty launcher directory
outside the managed runtime, or move a known legacy Vilox executable aside yourself
to reuse its path. The installer refuses an occupied path unless it contains the
identical launcher. This example migrates a machine already on runtime `0.0.9`
using the current installer and the same release.

```sh
export VILOX_BIN="$HOME/.local/vilox/bin"
curl -fsSL https://raw.githubusercontent.com/vilox-io/vilox/main/scripts/install.sh | VILOX_VERSION=0.0.9 sh
export PATH="$VILOX_BIN:$PATH"
command -v vilox
vilox version
```

Point the MCP host at the new launcher and restart its MCP process. An old host
configuration pointing directly at a version directory can keep starting that
version. A newer standalone build reports `cliMigration` when invoked directly
for an update. It leaves the caller's executable in place.

### Check the selected runtime and Engine

`installed` identifies the selected runtime. `current: true` means the selected
runtime is at least as new as the latest release. Engine handover is asynchronous. `engineUpdate` is the
Engine's snapshot when notified, and `restarted: false` means the CLI did not
restart it. A busy Engine waits for its device sessions and requests to finish.
A stopped Engine uses the selected runtime on its next start. If the installer
selected the runtime but could not notify the running Engine, the receipt
includes `engineNotifyError` alongside `installed`.

When upgrading a running 0.0.9 Engine across a schema change, allow one idle
update cycle (about a minute) for handover. New CLI and MCP calls can return
`ENGINE_HANDSHAKE_FAILED` during this interval. To choose the switch time,
finish active work, run `vilox engine stop --drain --wait`, run `vilox update`,
then run `vilox engine start`.

Use `vilox version` to inspect three distinct records. The top-level `version` is
the CLI build, `runtime` is the Runtime selected by `active.json`, and
`daemon.version` plus `daemon.buildId` identify the process actually serving the
Engine. `engine.status` exposes the same running-process identity as top-level
`version` and `buildId`, with the selected Runtime under `selected`. During an
update handover, `selected` can name a newer Runtime before the running process
has switched, so compare `daemon.version` and `daemon.buildId` to confirm what
is executing. Also compare `protocolVersion` and `schemaHash` with the
corresponding `daemon` fields. Once they match, verify `vilox workspace list`
and call `vilox_workspace` with `{"action":"list"}` from a fresh MCP process.
MCP discovery alone reads the client's local catalog. In Studio, an update state
of `idle` means that no update check is active, not that the installed Runtime is
the latest release.

## Build and verify a local candidate

Building produces a local candidate. Starting the Engine is a separate operator action.
Prepare the toolchains, platform SDKs, and scrcpy server listed in the repository README.
The macOS runtime includes the unsigned Android APK, both unsigned HarmonyOS
executor HAPs, and the unsigned physical iOS Runner. Device preparation
signs the executors locally for devices that require signing.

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

The physical executors ship unsigned. Device preparation uses signing
material on the Mac that runs the Engine.

- **Android**. Preparation uses the local JDK and Android SDK Build Tools to
  create and reuse a local signing identity for the Android executor.
- **HarmonyOS**. Import the DevEco debug configuration through the Studio
  device page. Vilox reuses the installed HAPs when both module versions
  match. For first installation and upgrades, it signs local copies and
  submits both modules in one cover install. Keep the original signing
  identity for in-place upgrades. See [Device signing setup](../docs/device-signing-setup.md).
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
- `packaging/plugin.py install-cli` generates a wrapper for the installed `bin/vilox`.
  Builds with managed CLI routing follow the active selection when invoked through
  that path. Keep the wrapper's original executable available. For wrappers pointing
  to older builds, use the one-time migration above.

The Go installer owns the registry. It validates the manifest, copies the candidate into
`versions/<version>-<installationId>/`, and publishes `active.json` atomically. Missing
components, conflicting entry points, and protocol mismatches fail the install.

An Engine first started with a custom `--state DIR` starts with an empty
workspace list. Create a managed workspace, register an existing project, or
install Lab explicitly.

## Upgrade from 0.3

Vilox 0.4 changes catalog sources, plugin registration, and case dependency
manifests. Upgrading the runtime does not migrate those records or rewrite existing
workspace files, case files, or old run directories. Keep or archive the files you
need; run retention still applies to unpinned finished runs.

Bring each workspace forward explicitly:

1. Re-add catalog sources in each workspace. Version 0.3 stored sources once for
   the machine, while version 0.4 stores them per workspace and does not import
   the old source list. Re-add the required sources with
   `vilox catalog source add --workspace WORKSPACE_ID ...` (`catalog.source.add`).
2. Select plugins for the workspace again. Version 0.3 plugin registrations do
   not contain the immutable package digest required by 0.4, so those records
   cannot be selected or verified until 0.4 packages are installed. Install or
   select plugins from the workspace's configured sources or a local package, then
   enable the versions that workspace should use. If you must reinstall a version
   recorded only in the 0.3 registry, stop the Engine and move the legacy `plugins/`
   directory aside as a backup before reapplying the plugin plan. With the default
   state layout this directory is
   `$HOME/Library/Application Support/dev.vilox.studio/plugins`; with `--state` it
   is `<state>/plugins`.
3. Update each case manifest and explicitly approve a fresh case plan. In
   `case.json`, replace dependency `entryId` with `id` and express compatibility
   with a semantic `version` range instead of the old exact `revision` dependency.
   Keep `revision` only when an exact catalog revision pin is intended. Add or
   refresh the source containing the updated package, generate a new `catalog.plan`,
   and apply it for each affected case so Vilox installs the updated manifest and
   files and records the new dependency lock. If a plan would overwrite local edits,
   it reports a `case-file-conflict`; preserve or reconcile those files before
   applying the plan.

For example, a 0.3 plugin dependency that used `entryId` and an exact `revision`
becomes a version range in 0.4:

```json
{
  "kind": "plugin",
  "id": "json-tools",
  "version": ">=1.0.0 <2.0.0",
  "actions": ["json.merge"]
}
```

For each 0.4 run, `bindings.json` `cases[].revision` is the catalog install
baseline. The executed case bytes and Worker snapshot are frozen separately under
`runs/<runId>/inputs/`. Runs created by 0.3 that lack that archive cannot use
`mode: reproduce` and fail with `RUN_REPRODUCE_INPUTS_UNAVAILABLE`; after
reconfiguring the workspace, use `mode: current` to create a new run from the
retained files. Reproduction also requires matching 0.4 plugin package files with
recorded package digests.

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

Release publishing has two operator-controlled stages. A manual workflow run
with empty inputs builds candidate assets on the default branch and uploads
them as an Actions artifact. It sets no tag. After the exact artifact is
verified and accepted, a second manual run promotes those same bytes by run ID,
SHA-256, and a device acceptance summary. The promotion job creates the release tag with `GITHUB_TOKEN`.

Start the candidate build and record the run ID from GitHub Actions. When
selecting a run from the list, match the dispatch time, actor, branch, and
expected source commit.

```sh
gh workflow run release.yml --ref main --repo vilox-io/vilox
gh run list --repo vilox-io/vilox --workflow release.yml --limit 5 \
  --json databaseId,headBranch,event,createdAt,status,conclusion,headSha
# Set RUN_ID to the databaseId of the run identified above, then read it back.
: "${RUN_ID:?set RUN_ID to the numeric id of the candidate run}"
gh run view "$RUN_ID" --repo vilox-io/vilox \
  --json databaseId,headSha,headBranch,event,status,conclusion,url
```

The record must show `event` `workflow_dispatch`, `headBranch` `main`, and the
intended `headSha`. Read the full source SHA into `SOURCE_SHA` and fail fast
when it is missing:

```sh
SOURCE_SHA="$(gh run view "$RUN_ID" --repo vilox-io/vilox --json headSha --jq .headSha)"
: "${SOURCE_SHA:?missing source SHA}"
```

Wait for that exact run to finish successfully, then download the artifact
named for the same full source SHA into a fresh directory:

```sh
gh run watch "$RUN_ID" --repo vilox-io/vilox --exit-status
STAGE="$(mktemp -d "${TMPDIR:-/tmp}/vilox-release-candidate.XXXXXXXX")"
ARTIFACT_DIR="$STAGE/release"
gh run download "$RUN_ID" --repo vilox-io/vilox \
  --name "vilox-release-$SOURCE_SHA" --dir "$STAGE"
```

Verify the signature, exactly four release files, the update descriptor, and
the archive checksum before trusting the candidate. Save the verifier output
and pin its archive digest and release tag for the promotion step, so the
approved bytes are identified by values recorded at acceptance time rather
than re-read at publish time:

```sh
python3 packaging/release.py verify --assets "$ARTIFACT_DIR" \
  --repository vilox-io/vilox > "$STAGE/verify.json"
CANDIDATE_SHA256="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["sha256"])' \
  "$STAGE/verify.json")"
RELEASE_TAG="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["tag"])' \
  "$STAGE/verify.json")"
: "${CANDIDATE_SHA256:?missing verified archive digest}"
: "${RELEASE_TAG:?missing verified release tag}"
```

Stop if verification fails. Do not substitute a locally rebuilt archive:
BuildID and mobile artifact version codes are unique per build, so approval
belongs to the downloaded bytes. For pre-release checks, install or update
from the verified archive payload only in isolated runtime and state
directories, run device acceptance on that installation, and record the
managed runtime's `active.json` `version`, `buildId`, and `installationId`.

Run the full [Vilox Lab suite](https://github.com/vilox-io/vilox-lab#run-cases) on the verified installation.
Set `LAB_ROOT` to the clean Lab checkout, `VILOX_RUNTIME` to the verified
candidate runtime, and `LAB_REPORT` to the report from one concurrent run
with one simulator and one physical device per platform. The inventory is
collected at acceptance time. The summary records the Lab revision and the
digest of the reviewed test identities alongside the product build and archive.

```sh
python3 packaging/acceptance.py collect --runtime "$VILOX_RUNTIME" --lab "$LAB_ROOT" > "$STAGE/lab-cases.json"
python3 packaging/acceptance.py audit --report "$LAB_REPORT" \
  --run-dir "$LAB_RUN_DIR" > "$STAGE/quality.json"
python3 packaging/acceptance.py summary --verify "$STAGE/verify.json" \
  --suite "$STAGE/lab-cases.json" --lab "$LAB_ROOT" --run-dir "$LAB_RUN_DIR" \
  --report "$LAB_REPORT" > "$STAGE/acceptance.json"
```

Set `LAB_RUN_DIR` to the raw directory for this run before running the commands.
The summary compares archived test identities and input files with the independent Lab revision recorded during collection.
For a per-case comparison, add `--baseline /path/to/previous/run` to the audit.
Review slow cells, unexpected errors and missing logs in `quality.json` even
when the aggregate P95 passes. Keep this diagnostic report local.

### Version-scoped acceptance

The default above is the strict matrix: one simulator and one physical device
per platform. A release may instead use a scope named in
`ACCEPTANCE_SCOPES` in `packaging/acceptance.py`, where each scope is bound to
exactly one candidate version. For v0.4.0 the scope `simulators-v0.4.0` accepts
one simulator per platform for 195 passing cells, with physical devices optional.
Declare it once when collecting the inventory; collection rejects the scope for
any other candidate version:

```sh
python3 packaging/acceptance.py collect --runtime "$VILOX_RUNTIME" --lab "$LAB_ROOT" \
  --scope simulators-v0.4.0 > "$STAGE/lab-cases.json"
```

The audit and summary commands are unchanged. The scope recorded in the
inventory flows into the summary, and the promotion-time `check` re-validates it
against the verified candidate version, so a run must cover exactly the scoped
devices: a missing simulator role, an additional physical device, a scope whose
version does not match the candidate, or a build or archive digest from another
candidate all fail the gate. Case identity and digest, per-role timing baselines,
overlapping device windows, evidence completeness, cleanup, and attempt matrix
coverage are enforced exactly as in the default matrix. The same scope cannot be
reused by a later version; narrowing another release requires a new named entry.
Running the full six-device matrix remains a valid acceptance for every version,
including v0.4.0.

The summary carries the run ID, device roles, case and pass counts, build
ID and archive digest. Keep the raw run directory for review. The workflow
checks the maintainer-supplied summary against the signed candidate and records
the accepted run in the Actions job summary. It cannot independently attest to
the underlying device execution.

After device acceptance and explicit release approval, promote the same
candidate bytes while the default branch still points at the accepted source
commit:

```sh
gh workflow run release.yml --ref main --repo vilox-io/vilox \
  -f candidate_run_id="$RUN_ID" -f candidate_sha256="$CANDIDATE_SHA256" \
  -F acceptance=@"$STAGE/acceptance.json"
```

When promotion completes, verify the exact tag recorded at acceptance time
and its release assets before announcing or upgrading users:

```sh
git ls-remote github "refs/tags/$RELEASE_TAG"
gh release view "$RELEASE_TAG" --repo vilox-io/vilox \
  --json tagName,targetCommitish,isDraft,isPrerelease,assets,publishedAt,url
```

Exercise the published first install with `scripts/install.sh` and the real
GitHub-asset upgrade with `vilox update` without `--runtime`. Both commands
verify the same signed release descriptor and archive digest that the
candidate verifier checked locally.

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

Dispatch the workflow on the default branch. The release version comes from `.codex-plugin/plugin.json`.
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
The candidate includes the unsigned Android APK, both unsigned HarmonyOS HAPs,
the iOS Simulator executor, and the unsigned physical iOS Runner. Device
preparation handles device signing on the user's machine.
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
| `$HOME/.local/bin/vilox` or `$VILOX_BIN/vilox` | Managed CLI and MCP launcher | Remove the launcher |
| `$HOME/Library/Application Support/dev.vilox.runtime` | Managed runtime versions, `active.json`, and runtime locks | Remove only after confirming no installed CLI or Engine uses it |
| `$HOME/Library/Application Support/dev.vilox.studio` | Workspace registry, sessions, model configuration, the capture CA material, and Engine state | Preserve unless you intentionally want to remove local user state |
| User-selected workspace roots | Cases, `runs/`, mocks, exported evidence, and workspace-specific files | Preserve or archive; deleting these removes user data |
| `$HOME/Library/LaunchAgents/dev.vilox.serve.plist` | Optional login service registration | Remove with `vilox service uninstall` when registered |

macOS Privacy & Security permissions are not files under these directories. Remove or
re-grant them in System Settings when changing a runtime's signing identity.

Treat workspace data, run evidence, and the capture CA as local sensitive data. Do not
remove a shared directory until every workspace and active Engine process has been checked.
