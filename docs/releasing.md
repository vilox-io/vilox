# Releasing Vilox

The `Release` workflow can build a signed candidate from `main` and publish the
same files after device verification, then verify clean public consumption of
the Go SDK. Both operations start with a manual dispatch on the default branch.

This page is the operator's checklist. The trust chain, signing keys, asset
layout, and migration behavior are documented in
[Runtime installation and updates](../packaging/upgrade.md).

## Release flow

1. Bump the version from its single source of truth:

   ```sh
   scripts/bump-version.py X.Y.Z
   ```

   This updates the product and package versions and regenerates contracts.
   Check with `scripts/bump-version.py --check-only X.Y.Z`. Native executor
   versions belong to the separately released Vilox Device module.
2. Keep development, integration and release separate. Run the standard
   PR checks. With release tags fetched, preview the candidate with
   `python3 packaging/acceptance.py plan`. Inspect the selected paths, case
   groups and platforms. Adjust the reviewed mapping before merge if a
   changed capability needs additional cases.
3. Dispatch `release.yml` on main when a release is requested. The default
   builds an impact plan. Only an explicit user request for the entire
   simulator matrix warrants `-f full_lab=true`. The job uploads
   `lab-plan.json`, `source-manifest.json` and the signed `release/` assets.
4. Follow [Impact-based acceptance](../packaging/upgrade.md#impact-based-acceptance).
   Run `packaging/acceptance.py qualify` against the installed archive. Reuse
   that report and raw run on recheck. Promote the same workflow artifact
   with the candidate run ID, SHA-256 and acceptance receipt. Promotion
   checks the plan from the original build and releases its exact assets.
5. The same promotion run then executes the `verify_public_sdk` job. It creates
   a clean external Go module, resolves `github.com/vilox-io/vilox@vX.Y.Z`
   through the public module proxy and checksum database, builds every published
   SDK package through an independent sample, and verifies the sample's output.
   If this job fails, the application release and tag remain published and the
   run reports `Application published; SDK verification pending`.

The signed descriptor determines the version tag. Pre-release versions (a `-` in the
version) publish as GitHub pre-releases.

## Coordinated contract changes

Change the canonical schema and all consumers together. Regenerate the
bindings, run the regression checks and exercise the affected CLI, MCP and
Studio paths. Document changes to stored data and any required migration.

## One product tag

Promotion creates exactly one Git tag, `vX.Y.Z`, for an accepted candidate.
End users, the installer, `vilox update`, and Go module consumers of
`github.com/vilox-io/vilox` all use that tag. The root module contains the
public `sdk/` packages, so plugin authors do not need a separate SDK release.

`engine/go.mod` is the internal module for the product host. Local builds and
the frozen packaging copy require `github.com/vilox-io/vilox v0.0.0` and
replace it with `..`, so Engine compiles against the SDK from the same source
snapshot. Engine ships inside the application and does not get an
`engine/vX.Y.Z` tag.

Keep published tags on their original commits. Pushing a tag alone never
publishes a release, and a failed release is replaced by a new version rather
than moving an existing tag.

Before a candidate is uploaded, CI and the release runner verify both Go
modules with `GOWORK=off`, `go mod tidy -diff`, `go mod verify`,
`go build ./...`, and `go vet ./...`. The independent SDK consumer check
derives the candidate file set from `git ls-files`, excludes nested modules,
rejects private material and resolves the candidate through a temporary file proxy
with an isolated module cache. The author sample imports the SDK libraries and
declares the commands under `sdk/plugin/examples/` as Go tools. The check compares
vendored SDK sources with the candidate byte for byte and builds both the sample
and the commands from `vendor` with `GOPROXY=off`.

The candidate source manifest includes the root `go.mod`, `go.sum`, `sdk/`,
Engine, and the remaining product sources. `packaging/sbom.py` collects the
same Go, npm, Node and Device inputs for CI and the plugin. The release tar
contains `compliance/LICENSE`, `compliance/NOTICE.txt`, `compliance/sbom.json`
and the referenced license and provenance files. The Device inventory also
travels intact under `native/compliance/`. Missing declarations, unresolved
sources and missing documents block signing.

## Verify the published Go SDK

The `verify_public_sdk` job runs after the `publish` job succeeds and executes:

```sh
python3 scripts/check-sdk-consumer.py --published vX.Y.Z
```

The workflow supplies the published tag from `needs.publish.outputs.tag`. Run
the same command from a repository checkout, replacing `vX.Y.Z` with the
published tag, with Go 1.26 or newer, Python 3, and network access to
`proxy.golang.org` and `sum.golang.org`.

In `--published` mode, the script creates a clean temporary author module and
isolated `GOPATH`, `GOMODCACHE`, and `GOCACHE` directories. It sets
`GOPROXY=https://proxy.golang.org` and `GOSUMDB=sum.golang.org`, clears
`GOPRIVATE`, `GONOPROXY`, and `GONOSUMDB`, and disables `GOWORK`, `GOENV`, and
toolchain downloads. The check resolves the SDK exclusively through the public
proxy and checksum database, using the local checkout only for the verification
script.

It verifies the exact resolved version, downloaded module checksum, and
isolated module cache. It confirms that `sdk/plugin` depends only on `sdk/types`
and the standard library and rejects Engine imports from the sample or example
commands. Finally, it vendors the module, checks the pinned version, builds the
sample and example commands offline and invokes the sample's `echo` command.

If the job fails, its summary and error annotation report
`Application published; SDK verification pending`. The GitHub release and tag
are left in place. Do not rebuild the version or move the tag. Use **Re-run
failed jobs** in the workflow run to retry only `verify_public_sdk`, or use the
command above. Publishing again rejects an existing tag, so re-running all jobs
cannot replace the release. If the published module itself is invalid, publish
a new version.

## The release runner

The release workflow runs on a self-hosted Apple silicon Mac with labels
`self-hosted, macOS, ARM64, vilox-release`. Hosted PR CI uses
`macos-15-intel`. It builds Worker and runs Engine and Studio regressions.
PRs that change the selected Device dependency or Runtime integration also
verify the signed Device release.

The release runner checks Xcode, `gh`, Go, Python and OpenSSL 3.
Install Python 3.12+ and use the Go version in `go.mod`. The workflow runs
the build job with `GOWORK=off`, prepares pinned Node under `.toolchains/`
and preserves this directory across checkouts. The product build consumes the signed
executor Runtime selected by `engine/go.mod`. The Device release owns the
mobile SDKs, native compilers and scrcpy build. For a pre-staged release,
see [Device integration](device-integration.md).

The Android APK, physical iOS Runner, and both HarmonyOS HAPs ship unsigned.
Vilox signs them on the operator's Mac when preparing devices that require
signing. The release workflow signs the checksums for the download archive.

### Operating the runner

The runner is registered as the launchd service `ai.vilox.github-runner` from
its runner directory. Confirm it is alive with:

```sh
launchctl list | grep vilox.github-runner
gh api repos/vilox-io/vilox/actions/runners
```

The second command should report the runner `online`. If it is offline, restart
the launchd service or run the runner directory's `./run.sh`, and check the
runner logs for a failed token or a moved runner directory.

To register a second runner on another Mac, download the runner package from the
repository's settings, then:

```sh
./config.sh --url https://github.com/vilox-io/vilox --token <registration-token> \
  --labels self-hosted,macOS,ARM64,vilox-release
```

Provision the same toolchains listed above, then install it as a service with
`./svc.sh install && ./svc.sh start`.

> **Do not run a long iOS Simulator capture while a release is in flight.** A
> capture points the Mac system proxy at Vilox, and the runner shares that Mac.
> The runner recovers on its own, but a release that overlaps minutes of
> simulator capture can see transient connection jitter. Release from a quiet
> machine, or stop simulator capture first.

## User-side install and update

First install uses `scripts/install.sh`, which pins the Ed25519 public key for
the trust anchor. It verifies `SHA256SUMS.sig`, checks the archive against the
signed digest, then installs the CLI and runtime. Later upgrades run
`vilox update`, which reads the signed `update.json` from the latest release,
verifies the same key, and swaps the runtime in place.

If the macOS code-signing identity changes between installations, the
installer refuses the replacement and reports
`RUNTIME_SIGNING_IDENTITY_CHANGED`. Moving a development runtime aside before
reinstalling is documented in
[Migrate a development runtime](../packaging/upgrade.md#migrate-a-development-runtime).
