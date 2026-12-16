# Contributing to Vilox

By participating in this project, you agree to follow the
[Code of Conduct](CODE_OF_CONDUCT.md).

Report a bug with the Vilox version, device platform, expected behavior, and
minimal steps to reproduce it. For a proposed feature, describe the mobile
workflow it would support. See the [security policy](SECURITY.md) for vulnerability reporting.

## Local checks

Reproduce a device bug with the [installed release](README.md#install) and
[one file from the 65-case source Lab](https://github.com/vilox-io/vilox-lab#run-cases). For Mock
behavior, try `tests/network-variants.vilox.ts` from the Lab repository root.
For a documentation change, check the links and examples and run `git diff --check`.

While iterating, run the checks for the component you changed. Paths start at
the repository root.

| Component | Tools | Run in the indicated directory |
| --- | --- | --- |
| Root Go SDK (`go.mod`, `sdk/`) | Go 1.26 | `GOWORK=off go mod tidy -diff`, `GOWORK=off go mod verify`, `GOWORK=off go build ./...`, `GOWORK=off go vet ./...` |
| Engine, CLI or MCP (`engine/`) | Go 1.26, Command Line Tools on macOS | `gofmt -l ./internal ./cmd` (expect no output), `GOWORK=off go mod tidy -diff`, `GOWORK=off go mod verify`, `GOWORK=off go build ./...`, `GOWORK=off go vet ./...` |
| Worker (`worker/`) or Studio (`studio/`) | Node 24 and npm | `npm ci` on first use or after lockfile changes, then `npm run -s check` in the changed package |
| Android (`device/android/`) | JDK 17, Gradle 8.13, Android SDK 36 and Build Tools 36.0.0 | `gradle :app:assembleDebug` in a login shell |
| iOS (`device/ios/`) | Xcode and iOS Simulator SDK | `xcodebuild -project Vilox.xcodeproj -scheme ViloxAutomation -sdk iphonesimulator -destination 'generic/platform=iOS Simulator' CODE_SIGN_IDENTITY=- DEVELOPMENT_TEAM= build-for-testing` |
| HarmonyOS (repository root) | DevEco Studio and OpenHarmony SDK | `python3 scripts/build-harmony.py --target default` and `python3 scripts/build-harmony.py --target ohosTest` |

Run `python3 scripts/check-sdk-consumer.py` to verify the independent plugin
author workflow. It consumes the root SDK module through a temporary module
proxy built from `git ls-files` and builds with `GOPROXY=off`. Candidate files
must be tracked in Git, because untracked files and nested modules are excluded
from the module archive.

After editing `contracts/schema.json`, `contracts/*.schema.json`, or device
sources, regenerate from the root before building (Python 3.12+ and Go for
`gofmt`). Run the check separately and confirm exit code 0.

```sh
python3 contracts/generate.py
python3 contracts/generate.py --check
```

Check affected producers and consumers together. For HarmonyOS UiTest changes,
also run `python3 scripts/build-harmony.py --bridge-only` and include both `.so` files.

To build and check Engine, Worker and Studio together, run from the root
with Go, Node, npm and Python installed.

```sh
make engine worker studio
make check
git diff --check
```

## Verify device behavior

For Engine or device changes, [build the candidate](README.md#build-from-source)
on an Apple silicon Mac with all three mobile toolchains and the pinned scrcpy
server. The standard build contains the Runtime without an example workspace.
Run the separate `vilox-lab` checkout against that candidate; Lab is versioned
and released from its own repository.

From the repository root, verify the build with
`python3 packaging/plugin.py verify --plugin .checks/plugin-candidate/plugin`.
If the Engine is running, use the current CLI to run `vilox engine stop --drain --wait`.
Then install and start the candidate.

```sh
python3 packaging/plugin.py install-cli \
  --plugin .checks/plugin-candidate/plugin --destination "$HOME/bin/vilox"
export PATH="$HOME/bin:$PATH"
vilox engine start
vilox version
vilox workspace list
```

Check that `daemon.phase` is `ready`, `version` matches `runtime.version`
and `runtime.buildId` matches `buildId` in `.checks/plugin-candidate/build-receipt.json`.
[Register the separate `vilox-lab` checkout](https://github.com/vilox-io/vilox-lab#register-this-lab-directory)
once as **Vilox Lab**. Select that workspace by its `root`,
[prepare the device again](https://github.com/vilox-io/vilox-lab#prepare-the-device-and-capture-ca) and rerun the affected files.

## Pull requests

[PR CI](.github/workflows/ci.yml) checks layout, contracts, the root SDK and
Engine Go modules, independent SDK consumption, Worker and Studio.
Contributors verify packaging, installation and device behavior locally.
Report each step separately in the [PR template](.github/PULL_REQUEST_TEMPLATE.md)
and include [device evidence](https://github.com/vilox-io/vilox-lab#run-one-file-on-one-device) for each `runId`.
List any missing toolchains or devices and the cases a maintainer needs to run.

Record the reviewed Lab revision used for acceptance. If you add a regression
case, show that it reproduces the bug on the previous Runtime and passes on the
candidate. Explain changes to existing expectations or fixture data and ask a
Lab maintainer to review them.

Keep third-party source references, licenses, and adaptation notes with the
affected code. Use sanitized reproductions when sharing logs or run evidence.

## Releasing

Maintainers can [promote a candidate after device acceptance](docs/releasing.md).
The release build contains the Runtime without a Lab example workspace, and
acceptance runs from the separately versioned `vilox-lab` checkout. Promotion
creates the single `vX.Y.Z` tag. Go consumers resolve the root SDK module
`github.com/vilox-io/vilox` from that tag, while Engine ships inside the
application.
