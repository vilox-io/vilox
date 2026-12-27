# Runtime installation and updates

The CLI, MCP server, and browser UI share the runtime registry for the current OS user.

## Install from GitHub Releases

The release installer targets Apple silicon Macs and requires OpenSSL 3 or newer.
Ed25519 verification fails under the macOS system LibreSSL. The installer uses
OpenSSL on `PATH` first and otherwise probes the Homebrew `openssl@3`
installation, so installing Homebrew's `openssl@3` is enough even though brew
does not link it onto `PATH`.

```sh
brew install openssl@3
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

### Check the selected runtime and Engine

`installed` identifies the selected runtime. `current: true` means the selected
runtime is at least as new as the latest release. Engine handover is asynchronous. `engineUpdate` is the
Engine's snapshot when notified, and `restarted: false` means the CLI did not
restart it. An automatic handover waits for in-flight requests, device sessions and
runs from input collection through queueing and final cleanup. During the
handover, new runs, reruns and case qualification return `ENGINE_UPDATE_HANDOVER`.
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
Follow [Build from source](../README.md#build-from-source) to prepare Node and
download the pinned Go module. With `GOWORK=off`, the packager verifies the
matching signed Device Runtime. [Local Device builds](../docs/device-integration.md)
require a workspace that explicitly selects the local module.
The macOS runtime includes the unsigned Android APK, both unsigned HarmonyOS
executor HAPs, and the unsigned physical iOS Runner. Device preparation
signs the executors locally for devices that require signing.

```sh
GOWORK=off python3 packaging/plugin.py build --output .checks/plugin-candidate --unsigned
python3 packaging/plugin.py verify --plugin .checks/plugin-candidate/plugin
```

`--output` accepts a new or empty directory or a previous Vilox candidate whose
build receipt matches its path, plugin and bundled runtime. Keep unrelated files
outside this directory. The builder rejects symlinks and unrecognized nonempty
outputs. It builds and verifies in a sibling directory before exchanging the
directories atomically. The candidate includes the CLI and Engine in `runtime/bin/`, browser files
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
- Concurrent `vilox update` downloads use private staging directories. Under the
  publication lock, the CLI selects a feed download only if it is newer than the
  active runtime. A superseded download reports `current: true`.
- Run `vilox update --runtime DIR` with a locally built or independently verified payload.
  This explicit selection can also switch to an older version.
  The local install path validates the manifest and file inventory. The CLI then publishes
  the runtime and tells a running Engine to reread `active.json`. A stopped Engine picks up
  the runtime at its next start.
- `packaging/plugin.py install` calls the Go installer and configures the plugin's MCP
  command to use the managed copy.
- `packaging/plugin.py install-cli` generates a wrapper for the installed `bin/vilox`.
  Keep the wrapper's original executable available so it can follow the active runtime.

The Go installer owns the registry. It validates the manifest, copies the candidate into
`versions/<version>-<installationId>/`, and publishes `active.json` atomically. Missing
components, conflicting entry points, and protocol mismatches fail the install.

An Engine first started with a custom `--state DIR` starts with an empty
workspace list. Create a managed workspace, register an existing project, or
install Lab explicitly.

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
Each build has its own build ID. Approval belongs to the downloaded bytes. For pre-release checks, install or update
from the verified archive payload only in isolated runtime and state
directories, run device acceptance on that installation, and record the
managed runtime's `active.json` `version`, `buildId`, and `installationId`.

### One full Lab run per release candidate

During development, exercise affected cases and run the normal PR checks.
Use the downloaded candidate for the full matrix. A performance investigation
can add a separate previous-version baseline. A normal release only needs the
candidate run.

Set `LAB_ROOT` to a clean [Vilox Lab checkout](https://github.com/vilox-io/vilox-lab),
`LAB_WORKSPACE` to its workspace ID, and `VILOX_RUNTIME` to the installed directory
containing the verified manifest. Start and prepare the isolated candidate using
the same launcher that Lab will call. For example, create this launcher in the
private stage with the environment variables exported for the session.

```sh
export VILOX_RUNTIME_ROOT VILOX_RUNTIME
export CANDIDATE_STATE="$STAGE/state"
cat > "$STAGE/candidate-cli" <<'SH'
#!/bin/sh
set -eu
exec "${VILOX_RUNTIME:?}/bin/vilox" --state "${CANDIDATE_STATE:?}" "$@"
SH
chmod 700 "$STAGE/candidate-cli"
"$STAGE/candidate-cli" version
```

Set `CANDIDATE_STATE` to the actual isolated state path if it differs. The
launcher must select the same runtime installation and running Engine used for
preparation. Coordinate access to shared simulators before starting the Engine.

### Version-scoped acceptance

The default scope requires a simulator and a physical device for each platform.
A version-specific scope listed in `ACCEPTANCE_SCOPES` selects the approved
matrix for that version. For example, Vilox 0.6.6 accepts one Android, one iOS
and one HarmonyOS simulator. All 195 cells must pass together.

```sh
python3 packaging/acceptance.py qualify --stage "$STAGE" --lab "$LAB_ROOT" \
  --runtime "$VILOX_RUNTIME" --vilox "$STAGE/candidate-cli" \
  --workspace "$LAB_WORKSPACE" --scope simulators-v0.6.6 \
  --device "$ANDROID_ID" --device "$IOS_ID" --device "$HARMONY_ID"
```

Use the scope declared for the release. For the default matrix omit `--scope`
and supply six `--device` arguments. Lab builds its fixture apps by default.
Use `--no-build` only when the fixture artifacts have already been verified
against the same revision.

The command verifies the archive against the signed checksums and compares the result
with `verify.json`, checks the
selected build, ready Engine, device roles and reviewed case inventory, then
invokes Lab's own `run.py`. It saves `lab-cases.json`, `lab-report.json`,
`quality.json` and, on success, `acceptance.json`. Review the local quality
report for slow cells, unexpected errors and missing logs. Keep the raw run
under `$LAB_ROOT/runs/` for review. The acceptance receipt is the only Lab
file supplied to promotion.

Recheck the same report without the CLI, Engine or devices:

```sh
python3 packaging/acceptance.py qualify --stage "$STAGE" --lab "$LAB_ROOT"
```

If the command was interrupted after submission, check the original run before
taking any further action. Supply its saved report with `--report PATH` and, if
the raw directory moved, `--run-dir PATH`. An existing inventory without a
report prevents another submission. A failed run remains available for
diagnosis. Use a fresh stage for a new candidate or a deliberate new attempt
after resolving a failure.

The individual `collect`, `audit`, `summary` and `check` commands remain available.
For per-case comparisons, pass `--baseline /path/to/previous/run` to `audit` with
the existing report and raw run directory.

Earlier simulator scopes remain bound to the corresponding release versions.
For the 0.4.1 simulator preflight, collect with `--scope simulators-v0.4.1`
and save the inventory and summary separately. The promotion command rejects
this preflight summary. Collect without a scope for the full six-device run.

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
GOWORK=off python3 packaging/release.py sign \
  --runtime .checks/plugin-candidate/plugin/runtime \
  --version <version> --tag v<version> \
  --output dist/release \
  --signing-key ~/vilox-release-signing-key.pem
```

Dispatch the workflow on the default branch. The release version comes from `.codex-plugin/plugin.json`.
The release workflow uses a self-hosted Apple silicon Mac labeled
`vilox-release`. Install Xcode, Python 3.12+, OpenSSL 3, Go and `gh` on the runner.
The workflow prepares pinned Node, builds with `GOWORK=off` and `--release`, and verifies the
Device distribution pinned in `engine/go.mod`. See [Device integration](../docs/device-integration.md).
Use `-f checkout_ssh=true` on a build dispatch when the runner is provisioned with a GitHub SSH identity and known host key. This selects SSH only for that repository checkout. Keep the normal promotion inputs for publishing.
The Device release process owns the native toolchains and the scrcpy build.
The candidate includes the unsigned Android APK, both unsigned HarmonyOS HAPs,
the iOS Simulator executor, and the unsigned physical iOS Runner. Device
preparation handles device signing on the user's machine.
The workflow uploads the archive, `SHA256SUMS`, `SHA256SUMS.sig`, and `update.json`
to the same GitHub release. It publishes pre-release versions as GitHub pre-releases.

Before changing the runtime for a running Engine, inspect it with `vilox engine status`.
To let runs finish, check each one in Studio or with `vilox run get --run-id RUN_ID`
until it reaches a terminal status. Then use `vilox engine stop --drain --wait`.
An explicit stop cancels active runs, including those waiting for a device.
`--drain` waits for in-flight requests. `--wait` confirms process exit and the
final state of the instance that accepted the stop.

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
