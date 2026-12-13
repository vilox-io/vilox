# Releasing Vilox

The `Release` workflow can build a signed candidate from `main` and publish the
same files after device verification. Both operations start with a manual
dispatch on the default branch.

This page is the operator's checklist. The trust chain, signing keys, asset
layout, and migration behavior are documented in
[Runtime installation and updates](../packaging/upgrade.md).

## Release flow

1. Bump the version from its single source of truth:

   ```sh
   scripts/bump-version.py X.Y.Z
   ```

   The script edits `.codex-plugin/plugin.json` and propagates the version to
   every hand-written location (engine, worker, Android, HarmonyOS, iOS, and the
   package manifests), regenerates the contract bindings, and advances the
   integer build numbers. Re-running it for the same target is idempotent. Check
   the result with `scripts/bump-version.py --check-only X.Y.Z`.
2. Commit the bump and push it to `main` so the tag points at reviewed source.
3. Run `gh workflow run release.yml --ref main` with empty inputs. The release
   runner builds the payload and uses its Worker to collect the Lab inventory.
   The Actions artifact contains `lab-cases.json` and the four signed or
   signature-verified release assets in `release/`. Record the run ID and source commit.
4. Follow [Publish a GitHub release](../packaging/upgrade.md#publish-a-github-release)
   to verify the downloaded archive and run device acceptance. Supply the candidate run ID, verified SHA-256 and the six-device Lab summary
   from `packaging/acceptance.py` to the second workflow dispatch. It creates the
   version tag and publishes those files while `main` still points to the
   verified commit.

The signed descriptor determines the version tag. Pre-release versions (a `-` in the
version) publish as GitHub pre-releases.

## Two kinds of tag

The repository publishes two independent tags for every release. They serve
different consumers.

| Tag | Created by | Consumed by |
| --- | --- | --- |
| `vX.Y.Z` | Promotion of the accepted candidate | End users, the installer, and `vilox update` |
| `engine/vX.Y.Z` | Maintainer after promotion | Go module consumers of `github.com/vilox-io/vilox/engine` |

Go plugins pin the engine module by version. After publishing a `vX.Y.Z`
release, tag the same commit for the module resolver:

```sh
git tag engine/vX.Y.Z 'vX.Y.Z^{commit}'
git push origin engine/vX.Y.Z
```

Both tags must point to the same verified commit. Pushing a tag alone never
publishes a release.

## The release runner

The complete payload needs DevEco's bundled Hvigor and native compilers plus an
OpenHarmony SDK, none of which have an unattended public download. The release
therefore runs on a self-hosted Apple silicon Mac carrying the labels
`self-hosted, macOS, ARM64, vilox-release`. The hosted `macos-15` CI image runs
only the source checks and never builds the payload.

The runner needs, before it can release:

- Xcode with the iOS Simulator SDK, Android Platform 36 and Build Tools 36.0.0,
  Android Platform Tools, JDK 17, `gh`, Go, and Python on `PATH`.
- DevEco Studio at `/Applications/DevEco-Studio.app`, including its bundled
  Node, Hvigor, and OpenHarmony native compilers.
- An OpenHarmony SDK reachable through `OHOS_BASE_SDK_HOME`, a locally installed
  DevEco SDK, or the repository-local `.toolchains/ohos-sdk-26` fallback.
- The pinned Node and Gradle toolchains under `.toolchains/`, which the workflow
  prepares on the first run. The checkout step uses `clean: false` so they
  persist across jobs; deleting `.toolchains/` forces a re-download.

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

A development build and a signed release have different macOS code-signing
identities. The installer refuses to replace one with the other and reports
`RUNTIME_SIGNING_IDENTITY_CHANGED`. Moving a development runtime aside before
reinstalling is documented in
[Migrate a development runtime](../packaging/upgrade.md#migrate-a-development-runtime).
