<div align="center">

<img src="docs/brand/vilox-icon.png" width="72" height="72" alt="">

# Vilox

**Turn “can you test this?” into a test you can run again next release.**

Describe a goal in plain language on your Mac. Let Vilox explore your app
on an Android, iOS, or HarmonyOS simulator or phone. Confirm what should
happen, review the generated TypeScript test, then replay it independently.
When a step fails, Studio shows the expected and actual values alongside
the screenshot and UI tree from that step.

[简体中文](README.zh-CN.md) · [Install](#install) · [Lab example](#run-the-lab-example) · [Your first test](#use-your-own-app) · [Run evidence](#studio-run-results) · [CI](#ci) · [Guides](docs/index.md)

</div>

<a name="install-a-release"></a>

## Install

On an **Apple silicon Mac**, the [installer](scripts/install.sh) downloads and
verifies the latest stable [GitHub release](https://github.com/vilox-io/vilox/releases).
The installer needs **OpenSSL 3** or newer and looks on `PATH` first, then the
Homebrew `openssl@3` location. If neither exists, install Homebrew from
[brew.sh](https://brew.sh), then run the first command below. If OpenSSL 3 is
already available, start at `curl`.

This guide covers Vilox 0.6.9. The installer downloads the latest published release. Run
`vilox version` after installing. If your version differs, use the README at
the matching release tag or [build from source](#build-from-source) to try
this revision.

Upgrading an existing installation? See [Updates](#updates).

```sh
brew install openssl@3
curl -fsSL https://raw.githubusercontent.com/vilox-io/vilox/main/scripts/install.sh | sh
export PATH="${VILOX_BIN:-$HOME/.local/bin}:$PATH"
command -v vilox
vilox version
vilox web open
```

`vilox version` shows the CLI and runtime versions, including `runtime.buildId`.
`vilox web open` starts the local Engine on demand and opens Studio in your
browser. Set `VILOX_VERSION` to install a specific published release, or
`VILOX_BIN` to choose the launcher directory. To run the current source tree,
[build from source](#build-from-source).

### Go and managed tools

**Go 1.26+** is required to install source-built Go plugins (including the
community `json-tools` plugin) and to author plugins. `vilox status` reports
whether required tools are usable. `vilox status --fix` checks for missing or
incompatible tools and installs only what needs repair into Vilox-managed
locations: Go `go1.26.0`, Android Platform-Tools (`adb`), and OpenHarmony
`hdc` toolchains, and it triggers the Xcode Command Line Tools installation.
Downloads require network access. Explicit SDK locations you configured are not
replaced.

## Quickstart

After starting the Engine, check just the platform you plan to use with `vilox status --platform android`, `ios` or `harmony`. Add `--fix` to install missing tools for that platform.

To run the Lab example, choose **one or more platforms**, install their tools
on the Mac, and start a simulator for each platform you select. The simulator
versions below are the starting baselines for this quickstart, the Lab example,
and the own-app walkthrough in this README. They are not a claim that every
older OS release is supported.

| Platform | Local tools | Simulator for Lab |
| --- | --- | --- |
| Android | SDK Platform Tools (`adb`), Build Tools (`aapt2`, `apksigner`), JDK 17 (`keytool`) | Android Studio → Device Manager, API 26+ |
| iOS | Xcode with `xcrun simctl` and an installed simulator runtime | Xcode → Open Developer Tool → Simulator, iOS 17+ |
| HarmonyOS | DevEco Studio and OpenHarmony SDK `hdc` | DevEco Device Manager, API 22+. Before the first run, connect the emulator to a WLAN and finish input-method setup (Basic mode). |

The mobile executor packages have their own minimums: Android API 24+, iOS 16+,
and HarmonyOS API 22+. The Lab apps declare Android API 26+, iOS 16+, and
HarmonyOS API 20+; those are the sample apps' own minimums, not the quickstart
baseline. Your own app must also satisfy its own deployment target and SDK
settings.

Run `vilox device list` and look for `"kind": "simulator"`. If the target is missing,
check `failures` and the [SDK paths](docs/devices.md#工具发现), including
`ANDROID_HOME` or `OHOS_BASE_SDK_HOME` for a custom installation.

For iOS Simulator capture, Vilox temporarily switches the Mac system proxy and forwards other traffic to the previous proxy. For HTTPS decryption, run `vilox capture ca --device-id DEVICE_ID` once for each device and confirm trust. HarmonyOS has no read-only trust query, so `ca.status` may be `unknown`. See [Capture and Mock](docs/capture-and-mock.md).

### Run the Lab example

On a fresh installation with no workspace, Studio's home page asks which
platforms to verify: **all three simulators** (Android + iOS + HarmonyOS),
**Android + iOS**, or any custom selection. Vilox downloads only the official
[Vilox Lab](https://github.com/vilox-io/vilox-lab) release assets for the
selected platforms, verifies their size and SHA-256, and merges them into one
managed **Lab** workspace. It does not create a separate Lab for each platform,
and you do not need to download or extract archives, enter a directory, or
locate `example.json`.

After installation, the same page shows each platform's simulator status. When
every selected platform has an available simulator, Studio prepares any
required executors concurrently and runs the single example case across all
selected simulators in one run. If a selected platform has no simulator, is
occupied, or is missing its SDK or tools, Studio shows a prompt for that
platform and does not submit a partial run. Open the run details to see a
result column for each platform and inspect the `Nickname: Vilox` assertion
and screenshots. You can also [view a recorded example
screenshot](studio/public/lab-nickname.jpg) without a device.

To add another platform to the same Lab, select it on the example page and
click **添加平台并运行** (Add platform and run) to install only the missing platform. Existing
platforms, configuration, and run history are preserved. A removed Lab
workspace is not recreated on restart or upgrade; use **安装 Lab 示例**
(Install Lab example) in the workspace menu to install it explicitly again.

The CLI uses the same `lab.install` capability as Studio. Replace `platforms`
with any non-empty array of `android`, `ios`, and `harmony`:

```sh
vilox lab install --json '{"platforms":["android","ios"]}'
```

This lightweight first-run example covers simulators and contains one nickname
case. Physical devices still require separate connection, authorization,
signing, and preparation as described under [Physical devices](#physical-devices).
The full source Lab, including its acceptance suite, lives in the separate
[`vilox-lab`](https://github.com/vilox-io/vilox-lab#run-cases) repository;
clone and register that checkout to run the full acceptance suite.

### Turn an exploration into a test

After running the Lab example, open **设置 → AI 模型** in that workspace.
Follow the [AI model connection guide](docs/connecting-ai-model.en.md)
for provider endpoints, API-key storage, role bindings, and capability probing.
Start with one connection for planning and device actions. For image checks,
choose a model that accepts images. In Studio, select the simulator and try this task.

> Open Vilox Lab, go to Login & Forms, replace the nickname with Vilox,
> and verify that the page shows “Nickname: Vilox”.

Open **审阅用例** in the conversation. Select the observation after the edit
and enter `Nickname: Vilox` as the expected text for `lab-login-nickname-echo`.
Review the generated TypeScript, including how the app returns to the home
screen before each attempt. Choose **保存并检查**, then **验证并查看运行**
to replay it twice. Inspect each attempt in the report. If **验证能力** or
exploration fails, see [AI models and exploration troubleshooting](docs/connecting-ai-model.en.md#troubleshoot-exploration-failures).

## Use your own app

For your first test, choose **one simulator platform** and build a debug artifact
for that platform. The rest of the walkthrough is shared.

| Platform | Simulator artifact | Workspace package or bundle ID | `app install --path` |
| --- | --- | --- | --- |
| Android | Debug APK (`app-debug.apk`) | Android package ID, for example `com.example.app` | Workspace-relative APK file |
| iOS | Simulator `.app` directory (`Example.app`), not an `.ipa` | Bundle ID, for example `com.example.app` | Workspace-relative `.app` directory |
| HarmonyOS | Unsigned debug HAP from DevEco (`entry-default-unsigned.hap`) | HarmonyOS bundle name, for example `com.example.app` | Workspace-relative HAP file |

The simulator install path does not require physical-device signing material.
Physical devices use the per-platform preparation and signing flows described
under [Physical devices](#physical-devices).

In Studio, switch to or create a workspace from the workspace menu in the
upper-left corner. When creating one, choose **托管工作区** (Managed workspace)
to let Vilox create the directory, or **已有目录** (Existing directory) to
register a local project in place.

Open **设置 → 工作区与应用** (Settings → Workspaces & apps) to manage a
workspace and its applications. A workspace can have a primary application
(`appId` and `apps`) plus additional applications in `applications[]`.
Each configured application uses a logical application ID, stored separately
from its Android package ID, iOS Bundle ID, and HarmonyOS package ID.
Targets such as `android:physical` or `ios:simulator` override the platform
default. An additional application requires a name, a unique logical ID, and
at least one platform package ID. **添加应用** (Add application) updates only
the current workspace and does not create another workspace or move its
directory. Studio rejects duplicate logical IDs and duplicate package or
bundle IDs for the same platform within a workspace. Studio reopens the last
selected workspace on normal startup; a URL that names a workspace opens that
workspace instead.
Extension sources, workspace-selected and enabled plugins, plugin configuration,
resources, cases, sessions, model configuration, environment variables, and
credentials are isolated per workspace. Shared plugin accounts live in a
machine-level account library and take effect in a workspace after you bind
them to it.

Alternatively, use the CLI walkthrough below. It registers a workspace and uses
the returned `workspaceId` to select that workspace for subsequent commands.
First create the workspace directory and register it. Then copy the artifact for
your chosen platform into that directory and update the matching platform
mapping.

```sh
mkdir -p "$HOME/vilox-demo/cases"
vilox workspace create --root "$HOME/vilox-demo" --name demo --app-id demo
vilox device list
```

Use the returned `workspaceId` for `WORKSPACE_ID` and the emulator's `deviceId`
for every `DEVICE_ID`. Choose the matching block below; replace the source path
and `com.example.app` with the artifact's actual package or bundle ID.
`--workspace` and `VILOX_WORKSPACE` select the workspace for workspace-scoped
commands. `appId` identifies a logical application inside the workspace and is
separate from the platform package IDs.

**Android simulator**

```sh
cp /absolute/path/to/app-debug.apk "$HOME/vilox-demo/app-debug.apk"
export VILOX_WORKSPACE=WORKSPACE_ID
vilox workspace update --apps '{"android":"com.example.app"}'
vilox device prepare --device-id DEVICE_ID
vilox app install --device-id DEVICE_ID --path app-debug.apk
```

**iOS simulator**

```sh
cp -R /absolute/path/to/Example.app "$HOME/vilox-demo/Example.app"
export VILOX_WORKSPACE=WORKSPACE_ID
vilox workspace update --apps '{"ios":"com.example.app"}'
vilox device prepare --device-id DEVICE_ID
vilox app install --device-id DEVICE_ID --path Example.app
```

**HarmonyOS simulator**

```sh
cp /absolute/path/to/entry-default-unsigned.hap "$HOME/vilox-demo/app.hap"
export VILOX_WORKSPACE=WORKSPACE_ID
vilox workspace update --apps '{"harmony":"com.example.app"}'
vilox device prepare --device-id DEVICE_ID
vilox app install --device-id DEVICE_ID --path app.hap
```

When preparation returns `"ok": true`, the `app install` command installs the
artifact from its workspace-relative path. If preparation fails, check `reason`
and the [troubleshooting guide](docs/troubleshooting.md). For physical devices,
follow the matching [signing setup](docs/device-signing-setup.md).

Add one logical application to the current workspace with `applicationChange.after`.
For an edit, also supply the original entry from `workspace list` as `before`.
To remove it, supply only `before`. The Engine checks the reviewed ID, name
and platform mappings before saving.

```sh
vilox --workspace WORKSPACE_ID workspace update \
  --application-change '{"after":{"id":"demo-admin","name":"Demo Admin","targets":{"android":"com.example.demo.admin"}}}'
```

Save this as `$HOME/vilox-demo/cases/example.vilox.ts`. Replace `Home` with
the exact text of a unique label visible on launch. The same case works on all
three platforms.

```ts
import { expect, test } from '@vilox/test';

test('Shows the home screen', { timeoutMs: 60000 }, async ctx => {
  await ctx.app.launch();
  await ctx.ui.observe();
  await expect(ctx.ui.getByText('Home'), 'Home screen text').toBeVisible();
});
```

On HarmonyOS, `ctx.app.launch()` uses the installed bundle's default launch
entry. If your app requires a specific ability, pass
`await ctx.app.launch({ abilityName: 'EntryAbility' });`.

Check the file with `vilox case check --path cases/example.vilox.ts`.
When it returns `"ok": true`, run the test.

```sh
vilox run start --cases '["cases/example.vilox.ts"]' --device-ids '["DEVICE_ID"]' --wait
```

A file can register multiple `test()` blocks. Passing the file path runs every
registered test. To run only one, list the collected tests and combine their
returned `path` and `testId` as `path#testId`. The Worker assigns `testId`;
reports and reruns use that same `caseId`.

```sh
vilox case list --collect true
vilox run start --cases '["cases/example.vilox.ts#TEST_ID"]' --device-ids '["DEVICE_ID"]' --wait
```

### Physical devices

The release ships unsigned phone executors. Vilox signs them on your Mac
during [device preparation](docs/devices.md). Your app needs its own matching
[signing identity](docs/device-signing-setup.md).

- **Android** — Authorize USB debugging. Vilox generates a local key and reuses it for upgrades.
- **iPhone** — Pair in Xcode (`devicectl`) and enable Developer Mode. Signing requires Python 3, an Apple Development identity, and a profile covering the phone and your team's explicit Runner Bundle ID.
- **HarmonyOS** — Authorize `hdc`. In Studio, click **准备设备** and import the `build-profile.json5` generated by DevEco for `dev.vilox.mobile` on first install.

## Studio run results

`--wait` returns the finished report. Look for `result.status` equal to
`passed`. In the **demo** workspace, open **运行** (Runs), find `result.runId`,
open a case on one device, and select an assertion or failed step to inspect its
screenshot and UI tree. Each record identifies its logical application. This
[Lab run](https://github.com/vilox-io/vilox-lab) shows a text assertion across three simulators.

![Studio run matrix and selected Android text assertion](docs/images/studio-lab-run-matrix.webp)

To reopen a report, use `result.runId` for `RUN_ID`. For a failure, copy the
full `caseId` (including `#testId`) and `deviceId` from the same `result.cells`
row. `triage` returns the failed step and available evidence paths relative to
`runs/RUN_ID/` in the workspace.

```sh
vilox run get --run-id RUN_ID
vilox run diagnose --run-id RUN_ID
vilox run triage --run-id RUN_ID --cell-id 'CASE_ID/DEVICE_ID'
```

The [report model](docs/cli-and-mcp.md#运行矩阵与历史) keeps one aggregate row
per case and device in `matrix` and every raw execution in `result.cells`.
Append `--attempt 2` to inspect a second attempt. Check `run.cleanupErrors` and
`run.evidenceIncomplete` even when `result.status` is `passed`.

## CI

On a Mac runner, prepare the workspace, device, and app as above. Set
`VILOX_WORKSPACE` to the workspace ID, and save `report.json` as a job artifact.
`--wait` exits with code 0 when it retrieves a terminal report, even for a
failed test. Use `jq` to check every attempt and the cleanup fields reported by
your build.

```sh
vilox run start --cases '["cases/example.vilox.ts"]' --device-ids '["DEVICE_ID"]' --wait > report.json &&
  jq -e '.result.status == "passed"
    and (.result.cells | length > 0 and all(.status == "passed"))
    and (.matrix | length > 0 and all(.status == "passed" and .attempts > 0 and .attempts == .passedAttempts))
    and (.run.cleanupErrors | length) == 0
    and .run.evidenceIncomplete != true' report.json
```

Runs recorded before 0.2.0 use `captureCleanupErrors`, and their `matrix` lacks
the aggregate `attempts` and `passedAttempts` fields above. Use the matching
release-tag workflow for those runs.
The [workflow examples](.github/examples) use a registered workspace ID. For
project-specific runs, enter the project name from `vilox.config.ts`.

For Vilox contributions, [PR CI](.github/workflows/ci.yml) checks the repository
layout, contracts, Engine, Worker, and Studio. The [release workflow](.github/workflows/release.yml)
builds the Runtime release payload on an Apple silicon runner; Lab is released
from its own repository. See [local checks](CONTRIBUTING.md#local-checks)
and [device validation](CONTRIBUTING.md#verify-device-behavior).

## Community examples

[vilox-io/vilox-community](https://github.com/vilox-io/vilox-community)
has three reference cases for the Lab application (logical ID `lab`, platform
package IDs `dev.vilox.lab`).

- [Unicode input](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-login-unicode) checks a nickname with CJK characters and emoji.
- [Dialog interaction](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-overlay-dialog) locates a dialog and checks the confirmation result.
- [Dataset login](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-dataset-login) reads a nickname from the `sample-users` resource.

In Studio, switch to a workspace that contains the Lab application, open
**Extensions → Sources** (扩展 → 来源), and choose **接入 Vilox 社区**.
Extension sources, plugin selections and configuration, installed case
packages, and resource mounts are scoped to each workspace.
Connecting adds or reuses one read-only `repository` source for the current
workspace and does not change its default publishing target. That one source
discovers plugins, case packages, and resources together. Installing
`json-tools`, installing a case package, or mounting `sample-users` updates only
the current workspace. Under **用例包**, package visibility is matched by
`case.json`'s `app.id` against logical application IDs in the current workspace.
The community packages declare `app.id` as `lab`, matching the Lab
application's standard logical ID. Use logical ID `lab` and set its Android,
iOS, and HarmonyOS package or bundle IDs to `dev.vilox.lab`. Each application's
platform targets determine the actual package or bundle ID on a device.
Installing Dataset login automatically plans and mounts the `sample-users`
resource.
`catalog.caseSource.get/set` only manages the current workspace's default case
publishing target. When publishing a case package, you can explicitly choose
another source configured in the current workspace that allows case publishing.
See the [extension model](docs/extension-model.md) for the source layout and
installation rules.

## Capture and Mock

Choose the URLs to capture and [set up the proxy and HTTPS trust](docs/capture-and-mock.md)
for your device. In **抓包** (Capture), select the prepared device and click
**开始** (Start). Turn a response into a Mock rule or use `ctx.net.mock()` in
a case. In this Lab run the iOS Simulator displays `REST: Mock item`.

![Vilox Studio showing an iOS simulator screenshot where the Lab app displays the mocked REST item](docs/images/studio-lab-mock-response.webp)

## Documentation

- [Step-by-step tutorial](docs/quickstart.en.md) · [操作教程（简体中文）](docs/quickstart.md) · [Connect an AI model](docs/connecting-ai-model.en.md) · [Record and write cases](docs/writing-cases.md) · [Capture and Mock](docs/capture-and-mock.md) · [All guides](docs/index.md)
- [CLI and MCP](docs/cli-and-mcp.md) · [API reference](contracts/generated/operations.md) · [Repository layout](docs/repository-layout.md)
- [Troubleshooting](docs/troubleshooting.md) · [GitHub Issues](https://github.com/vilox-io/vilox/issues)

Studio, the CLI, and MCP share a local Engine and workspace files. Use
`vilox help run start` for command options or `vilox mcp` for a stdio MCP host.

## Extensions

Go plugins build independent executables with the [Go plugin SDK](sdk/plugin/README.md)
from the repository-root module `github.com/vilox-io/vilox`, using the single
product release tag `vX.Y.Z`. Engine is the local host that manages devices,
sessions, capture and Mock, extension processes, and run evidence.

Authoring a plugin requires **Go 1.26+**. The author flow is `vilox plugin
create`, `GOWORK=off go mod tidy`, `GOWORK=off go mod vendor`, `vilox plugin
check .`, and `vilox plugin build .`. Source plugins are rebuilt offline with
`CGO_ENABLED=0`, `GOFLAGS=-mod=vendor`, `GOWORK=off`, `GOPROXY=off`, and
`GOTOOLCHAIN=local`, so the package must include `go.mod`, `go.sum`, and
`vendor/` (including `vendor/modules.txt`). `go mod tidy` and `go mod vendor`
need access to the dependencies. `vilox plugin create` pins
`github.com/vilox-io/vilox` to the installed release tag; a scaffold produced
by an unreleased source build cannot be resolved from the public module proxy
until that tag is released. See [Plugins](docs/plugins.md) and the
[extension model](docs/extension-model.md#author-workflow) for details.

The [extension model](docs/extension-model.md) defines an extension source as
one repository and ref that provides plugins, cases, and resources, along with
dependency planning, installation, and resource lifecycle.

## Updates

Use `vilox update` with the managed launcher. It downloads and verifies the
latest release, publishes it as the selected runtime, then asks a running Engine
to hand over after its device sessions finish.

```sh
vilox update
vilox version
```

To choose the switch time, wait for each run to reach a terminal status in
Studio or with `vilox run get --run-id RUN_ID`. An explicit stop cancels active
runs. `--drain` waits for in-flight requests and `--wait` confirms the Engine
process has exited.

```sh
vilox engine stop --drain --wait
vilox update
vilox engine start
```

After a runtime update, prepare each device again before its next run. Restart
any open MCP process so it loads the new tool catalog. Point your shell and MCP host at the launcher. For
`ENGINE_HANDSHAKE_FAILED`, [check the CLI and Engine](docs/troubleshooting.md#engine_handshake_failed).

<a id="install-from-source"></a>

## Build from source

Build on Apple silicon with Go 1.26+, Python 3.12+, OpenSSL 3 and Xcode.
The packager uses the signed Device Runtime selected by `engine/go.mod`.
For unpublished changes or a local executor build, follow [Device integration](docs/device-integration.md).

The device executors and the device lock also ship as the standalone
[`vilox-device`](https://github.com/vilox-io/vilox-device) module for Go
programs and local stdio MCP clients that want direct device automation.
Use Vilox here when you need workspaces, cases, runs, capture and Studio;
use `vilox-device` when a program only needs to list, prepare, observe and
act on devices.

```sh
export GOWORK=off
go -C engine mod download github.com/vilox-io/vilox-device
python3 scripts/prepare-node.py
```

Build the development runtime. The build replaces its `--output` directory.

```sh
python3 packaging/plugin.py build --output .checks/plugin-candidate --unsigned
```

Verify the candidate. Before installing it, wait for active runs to finish,
then stop the running Engine with `vilox engine stop --drain --wait`.

```sh
python3 packaging/plugin.py verify --plugin .checks/plugin-candidate/plugin
python3 packaging/plugin.py install-cli \
  --plugin .checks/plugin-candidate/plugin --destination "$HOME/bin/vilox"
export PATH="$HOME/bin:$PATH"
vilox engine start
vilox version
vilox web open
```

`--unsigned` applies to the development runtime on the Mac. Device signing
happens during preparation. For `RUNTIME_SIGNING_IDENTITY_CHANGED`, follow the
[runtime migration guide](packaging/upgrade.md#migrate-a-development-runtime).

## Contributing

Bug reports, docs improvements, and pull requests are welcome. For a bug,
include the Vilox version, device platform, and steps to reproduce it. See the
[contribution guide](CONTRIBUTING.md) for local checks and device validation.

## License

Vilox is licensed under the [MIT Non-Commercial License](LICENSE):
free for personal, academic, educational, and community use; commercial use
of any kind requires a separate written license from the copyright holder.
See [NOTICE](NOTICE) for third-party components and their own license
information.
