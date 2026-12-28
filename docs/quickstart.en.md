# Run your first test with Vilox

[简体中文](quickstart.md)

[Installing a release](../README.md#install-a-release) requires an Apple silicon Mac and OpenSSL 3 or newer.
If OpenSSL 3 is not available on `PATH`, install Homebrew and OpenSSL as described in the README, then run the following commands in a terminal.

```sh
command -v vilox
vilox version
vilox web open
```

`command -v vilox` should point to the managed launcher installed in `$VILOX_BIN` or `$HOME/.local/bin`.
`vilox version` prints `version` for the CLI plus `runtime.version` and `runtime.buildId`. `vilox web open` opens Studio in your browser.
This guide covers Vilox 0.6.8. Check your installed version with `vilox version` and use the
matching tag on [GitHub Releases](https://github.com/vilox-io/vilox/releases).
To try features under development, [build from source](../README.md#build-from-source).

Studio installs the first-run Lab example from official
[Vilox Lab](https://github.com/vilox-io/vilox-lab) release assets for the
platforms you select, into one managed Lab workspace. The Vilox runtime does
not bundle the Lab apps, cases, or a Lab workspace. The full source Lab and its
acceptance suite remain in the separate `vilox-lab` repository.

To upgrade or migrate an existing installation, see [Updates](../README.md#updates).

## Prepare a simulator

Run `vilox engine start`, then `vilox status --platform android`. Use `ios` or `harmony` for other platforms. Review the `fix` field for setup instructions.

For the Lab example, prepare the tools and start one simulator for each platform you want to verify. You can select one platform or several.

| Platform | Where to start it | Tools Vilox uses |
| --- | --- | --- |
| Android | Android Studio → Device Manager | `adb` from Android SDK Platform Tools, Build Tools, and JDK 17. Vilox generates the executor signing key locally on first preparation. |
| iOS | Xcode → Open Developer Tool → Simulator | Xcode `simctl` and an installed iOS simulator runtime. |
| HarmonyOS | DevEco Studio → Device Manager | `hdc` from the HarmonyOS SDK. Set `OHOS_BASE_SDK_HOME` for a custom SDK location. |

On first use of a HarmonyOS simulator, wait for the system to finish booting and connect it to a WLAN, then open the input method from any text field and complete keyboard setup as you prefer. For Celia Keyboard, choose **Cancel** → **Use Basic mode**, select a keyboard layout and appearance, then tap **Done**. If the keyboard covers the input field and declares it occluded, the example can time out while entering the nickname. Check the screenshot from the failed step to confirm.

After starting a simulator, run `vilox device list` and verify that its `kind` is `simulator`. If the list is empty, inspect `failures` in the output and see the [device guide](devices.md).

For iOS Simulator capture, Vilox temporarily switches the Mac system proxy and forwards other traffic to the previous proxy. For HTTPS decryption, run `vilox capture ca --device-id DEVICE_ID` once for each device and confirm trust. HarmonyOS has no read-only trust query, so `ca.status` may be `unknown`. See [Capture and Mock](capture-and-mock.md).

## Run the example

On a fresh installation with no workspace, Studio's home page lists the platforms to verify directly: **all three simulators** (Android + iOS + HarmonyOS), **Android + iOS**, or any custom selection of one or more platforms. Vilox downloads only the official Vilox Lab release assets for the selected platforms, verifies their size and SHA-256, and merges them into one managed **Lab** workspace. It does not create a separate Lab for each platform, and you do not need to download or extract an archive, enter a directory, or provide `example.json`.

After installation, the same page shows each platform's simulator status. When every selected platform has an available simulator, Studio prepares any required executors concurrently and runs the single example case (`cases/first-run.vilox.ts`) across all selected simulators in one run. If any selected platform has no simulator, is occupied, or lacks its SDK or tools, Studio shows a prompt for that platform and stops without submitting a partial run.

Open the run details to inspect the multi-platform columns, the `Nickname: Vilox` assertion, and screenshots. You can also [view a recorded example screenshot](../studio/public/lab-nickname.jpg). The example checks the Lab app's nickname echo and runs offline.

To add a platform later to the same Lab, select it on the example page and click **添加平台并运行** (Add platform and run). Vilox downloads only the missing platform and preserves existing platforms, configuration, and run history. A removed Lab workspace is not recreated on restart or upgrade; use **安装 Lab 示例** (Install Lab example) from the workspace menu to install it explicitly again.

The CLI uses the same `lab.install` capability as Studio. For example, to install Android and iOS:

```sh
vilox lab install --json '{"platforms":["android","ios"]}'
```

Replace `platforms` with any non-empty array of `android`, `ios`, and `harmony`.

This lightweight first-run example covers simulators and contains one nickname case. Physical devices still require separate connection, authorization, signing, and preparation as described under [Physical devices](#physical-devices). The full source Lab and its acceptance suite live in the separate [`vilox-lab`](https://github.com/vilox-io/vilox-lab#run-cases) repository; clone and register that checkout to run the full acceptance suite.

## Use your own app

This walkthrough uses an Android emulator and a debug APK. Prepare the [Android tools](#prepare-a-simulator), the APK package name, and a unique piece of text visible on the app's first screen.

In Studio, select or create a workspace from the upper-left workspace menu. When creating one, choose **托管工作区** (Managed workspace) to let Vilox create the directory, or **已有目录** (Existing directory) to register a local project in place.

On a fresh installation with no workspace, you can also click **使用自己的 App** (Use your own app) on the Studio home page to create or register a workspace.

Open **设置 → 工作区与应用** (Settings → Workspaces & apps) and use **当前工作区的应用** (Applications in the current workspace) to add or edit applications: enter the application name, logical application ID `appId`, and Android, iOS, and HarmonyOS package IDs, with optional physical-device and simulator overrides. A workspace can have a primary application (`appId` and `apps`) plus additional applications in `applications[]`. Each configured application uses a logical ID stored separately from its platform package or bundle IDs. Targets such as `android:physical` or `ios:simulator` override the platform default. An additional application requires a name, a unique logical ID, and at least one platform package ID. **添加应用** (Add application) updates only the current workspace and does not create a workspace or move its directory. Studio also rejects duplicate logical IDs and duplicate package or bundle IDs for the same platform within a workspace.

Extension sources, workspace-selected and enabled plugins, plugin configuration, resources, cases, sessions, model configuration, environment variables, and credentials are isolated per workspace. Shared plugin accounts live in a machine-level account library and take effect in a workspace after you bind them to it. Studio restores the last selected workspace on normal startup; a URL that explicitly names a workspace opens that workspace instead.

Alternatively, use the CLI steps below. `workspaceId` selects the workspace, while `appId` identifies a logical application inside it.

### Create a workspace and configure the app

For the CLI path, choose a new directory, replace `/absolute/path/to/app-debug.apk` with the real path, and run the remaining commands in the same terminal. `workspace create` returns the new workspace's `workspaceId`. If you already registered this directory in Studio, run `vilox workspace list`, find the existing `workspaceId` by `root`, skip `workspace create`, and use that value as `WORKSPACE_ID` below.

```sh
vilox_demo_root="$HOME/vilox-demo"
mkdir -p "$vilox_demo_root/cases"
cp /absolute/path/to/app-debug.apk "$vilox_demo_root/app-debug.apk"
vilox workspace create --root "$vilox_demo_root" --name demo --app-id demo
vilox device list
```

`--app-id demo` sets the primary application's logical ID. It is stored separately from the platform package IDs.

Add one logical application to the current workspace with `applicationChange.after`.
For an edit, also supply the original entry from `workspace list` as `before`.
To remove it, supply only `before`. The Engine checks the reviewed ID, name
and platform mappings before saving.

```sh
vilox --workspace WORKSPACE_ID workspace update \
  --application-change '{"after":{"id":"demo-admin","name":"Demo Admin","targets":{"android":"com.example.demo.admin"}}}'
```

### Prepare the device and install the APK

Replace `WORKSPACE_ID` with the returned `workspaceId`, every `DEVICE_ID` below with the emulator's `deviceId`, and `com.example.app` with the APK's actual package name. `export VILOX_WORKSPACE=WORKSPACE_ID` selects the workspace for subsequent workspace-scoped commands. You can also pass `--workspace WORKSPACE_ID` on an individual command. In Studio you can also prepare the device and install the APK directly from **设备** (Devices).

```sh
export VILOX_WORKSPACE=WORKSPACE_ID
vilox workspace update --apps '{"android":"com.example.app"}'
vilox device prepare --device-id DEVICE_ID
```

After `device prepare` returns `"ok": true`, install the APK from its workspace-relative path. If preparation fails, check `reason` and the [troubleshooting guide](troubleshooting.md). When multiple Android devices are online, verify the target `deviceId` first and resolve any [executor signature conflict](troubleshooting.md#android_executor_signature_mismatch).

```sh
vilox app install --device-id DEVICE_ID --path app-debug.apk
```

### Check the first-screen text

Save the following test as `$HOME/vilox-demo/cases/example.vilox.ts` and replace `首页` with the exact text shown after the app launches.

```ts
import { expect, test } from '@vilox/test';

test('启动并看到首屏文本', { timeoutMs: 60000 }, async ctx => {
  await ctx.app.launch();
  await ctx.ui.observe();
  await expect(ctx.ui.getByText('首页'), '首屏文本').toBeVisible();
});
```

Check the case file first.

```sh
vilox case check --path cases/example.vilox.ts
```

When it returns `"ok": true`, run the case. `--wait` waits for the run to finish.

```sh
vilox run preflight --cases '["cases/example.vilox.ts"]' --device-ids '["DEVICE_ID"]'
vilox run start --cases '["cases/example.vilox.ts"]' --device-ids '["DEVICE_ID"]' --wait
```

Studio also offers this check in the run launcher. The disk reference measures the most recent passing archive that ran the same case/device combinations at the same repeat count. Screenshots, logs and captured requests change actual usage. If the host runs out of space or quota, the Engine stops dispatching work for this run and retains completed verdicts.

A file can register multiple `test()` blocks. Passing the file path runs every
registered test. To select one, list the collected tests and combine their
returned `path` and `testId` as `path#testId`. The Worker assigns `testId`;
reports, triage, and reruns use that same `caseId`.

```sh
vilox case list --collect
vilox run start --cases '["cases/example.vilox.ts#TEST_ID"]' --device-ids '["DEVICE_ID"]' --wait
```

### Read the results

`result.status` is the status of the entire run. The top-level `matrix` aggregates one row per case and device. Use `attempts`, `passedAttempts`, and `status` to inspect the verdict for a cell. `result.cells` keeps every execution attempt, so a later attempt does not overwrite the history of the same cell. In Studio, switch to the `demo` workspace, open **运行** (Runs), and find the record by `result.runId`. Each record identifies its logical application.

You can also replace `RUN_ID` with `result.runId` and inspect the result in the terminal.

```sh
vilox run get --run-id RUN_ID
```

Run status `passed` means the test passed. `failed` means the test failed. `unverified` means evidence is insufficient to decide whether the test passed or failed; it is neither passing nor failing, and default reruns include it. `unstable` means the same cell has both passing and failing execution records. `blocked`, `interrupted`, `skipped`, and `cancelled` indicate a blocked precondition, interrupted execution, inapplicable platform, and user cancellation respectively. Also inspect `run.cleanupErrors` and `run.evidenceIncomplete`. A business `passed` status does not hide either field.

If a case fails, find the cell in the top-level `matrix`. Combine the complete `caseId`, including `#testId`, with `deviceId` using `/` as the `cellId`. By default, triage reads the representative record for the cell. `attempt` is one-based and selects an execution from `result.cells`.

```sh
vilox run diagnose --run-id RUN_ID
vilox run triage --run-id RUN_ID --cell-id 'CASE_ID/DEVICE_ID'
vilox run triage --run-id RUN_ID --cell-id 'CASE_ID/DEVICE_ID' --attempt 2
```

Triage returns structured facts: `facts` lists the failure category, cited steps, the assertion's expected and actual values, network decisions, and evidence gaps. The collapsed observation window distinguishes observations a check declared (`declared`) from observations that merely preceded the failure (`preceding`); adjacency shows timing, not causality. When the window's batches cannot be added together, `aggregationGap` says why, while `detailStep` and `detailNetwork` report one original batch, and overlapping batches cannot be summed. `authorFailure` cites the archived author-side failure with the same code, and its `index` counts from 0 within the stage rather than numbering the failed step; `messageCode` keeps only a leading strict error code. `precedingInput` is the executor receipt for the immediately preceding input, proving delivery without inferring which receiver it hit. `--compare-run-id RUN_ID` names an earlier run from the same workspace and `comparison` reports the first verifiable difference; without it, triage looks back at up to 20 recent runs for a comparable passing attempt. The network section lists the exclusion dimension per condition (host, path, method and so on) and each candidate's outcome, which shows why a request did not match.

After fixing the source, rerun only the cells that need attention. By default, `reproduce` uses the source and bindings archived with the run. `current` uses the current workspace's case files and bindings. For a cross-machine rerun, the optional `deviceMap` explicitly maps the recorded device IDs to local devices of the same platform and device kind. `cells` are selected by the recorded device IDs.

```sh
vilox run rerun --run-id RUN_ID --cells '[{"caseId":"CASE_ID","deviceId":"DEVICE_ID"}]'
vilox run rerun --run-id RUN_ID --cells '[{"caseId":"CASE_ID","deviceId":"DEVICE_ID"}]' --mode current
```

A rerun returns a new `RUN_ID` and keeps the archived run. To carry the source, configuration, and result evidence to another existing workspace, export a `.vilox.zip` reproduction bundle and import it there.

```sh
vilox run export --run-id RUN_ID
vilox run import --workspace TARGET_WORKSPACE_ID --file path/to/run.vilox.zip
```

`TARGET_WORKSPACE_ID` is the target workspace's `workspaceId`. Import restores the archive under that workspace's `runs/<fresh-local-ID>` and returns the local `runId` and the archive's `sourceRunId`. Pass that `runId` to `run.rerun`. The imported record appears in the workspace's run history with its logical application. Inline resources travel with the archive. Git references and plugins retain exact locks only, and the target workspace must already have the locked content and plugin packages available. Import does not install plugins, start a rerun, or perform device operations. For fields and MCP mappings, see [CLI and MCP](cli-and-mcp.md#运行矩阵与历史).

## Manage workspaces, applications, and run history

Use the workspace menu in Studio's upper-left corner to switch workspaces, create one, or open **管理工作区** (Manage workspaces). When creating one, choose **托管工作区** (Managed workspace) to let Vilox create the directory, or **已有目录** (Existing directory) to register a local project in place. In **设置 → 工作区与应用** (Settings → Workspaces & apps), the **工作区** (Workspaces) section lists all workspaces and lets you switch between them, while **当前工作区的应用** (Applications in the current workspace) adds or edits logical applications with their `appId` and platform package IDs.

On a fresh installation with no workspace, Studio's home page shows the platform picker for installing the Lab example, and also offers **使用自己的 App** (Use your own app) to create or register a workspace. Studio restores the last selected workspace on normal startup; a URL that names a workspace selects that workspace instead. Keep at least one ordinary workspace. A Lab example workspace can be removed when it is the sole workspace; Vilox does not recreate it on restart or upgrade, and you can install it explicitly again with **安装 Lab 示例** (Install Lab example) from the workspace menu.

Before removing a workspace, check its name, path, case files, and run count. A normal removal clears the workspace registration and that workspace's Vilox-private configuration, including application configuration, plugin selections and configuration, sessions, model configuration, workspace environment variables and credentials, catalog source state, and capture hosts. Shared plugin accounts in the machine-level account library are preserved. It preserves project files, cases, Mocks, and run archives in the directory. Automatic cleanup no longer covers those archived runs. A managed directory can also be deleted permanently, including all cases, Mocks, pinned runs, and other files. Vilox never deletes an external directory. Removing an additional application only removes it from the current workspace's application list and keeps the workspace directory, cases, Mocks, run records, plugins, and capture hosts.

```sh
vilox workspace create --name demo
vilox workspace list
vilox workspace preview --workspace-id WORKSPACE_ID
vilox workspace export --workspace-id WORKSPACE_ID
vilox workspace import --path /absolute/path/to/export.vilox-workspace.zip --name demo-copy
```

CLI `workspace` commands manage workspaces. `WORKSPACE_ID` is the workspace identifier returned by `workspace create` or `workspace list`. A workspace can contain a primary application (`appId` and `apps`) and additional applications in `applications[]`; each uses a logical ID and its own platform package IDs. Each workspace separately stores extension sources, workspace-selected plugins and plugin configuration, resources, cases, sessions, model configuration, environment variables and credentials, and run archives. Shared plugin accounts remain in the machine-level account library and are explicitly bound to a workspace. The exported workspace archive (`.vilox-workspace.zip`) includes the workspace name, logical applications and platform package IDs, `vilox.config.ts`, `.vilox.ts` cases, Mocks, relative dependencies of those files, and portable configuration such as the workspace capture host list. It excludes run archives, extension source configuration, plugin selections, resource mounts, models, environment variables, credentials, and signing material. On a new machine, reconnect extension sources and reconfigure plugin selections, resource mounts, environment variables and secrets, models, signing material, and local app packages. To move evidence for a specific run, use `run export` above and import it into the target workspace.

The Studio **运行** (Runs) view shows runs for all logical applications in the current workspace. Click a device column header to inspect progress, phase durations, and slow cases. Click **耗时** (Durations) to compare devices and **趋势** (Trends) to inspect historical variation. **管理** (Manage) in run history supports filtering, pinning, and bulk deletion. Pinning protects a run from automatic cleanup. Cancel the pin before deleting that run individually. When using CLI run management for a workspace, pass its `workspaceId` with `--workspace`.

```sh
vilox --workspace WORKSPACE_ID run manage --action list
vilox --workspace WORKSPACE_ID run manage --action pin --run-ids '["RUN_ID"]'
vilox device groups --action save --name simulators --device-ids '["DEVICE_ID"]'
vilox device groups --action list
```

## Physical devices

Connect and prepare physical devices separately as described in the [device guide](devices.md), including authorization, executor signing, and signing the app under test. Physical-device executors in the release bundle are signed on your Mac. The first-run Lab example installs simulator apps only; the full source Lab on physical devices follows the separate repository's guide.

- Android uses the JDK and Android SDK Build Tools for signing. Later upgrades reuse the local key.
- iPhone requires an Apple development certificate and a development provisioning profile that matches your Runner Bundle ID and covers the target iPhone.
- For the first HarmonyOS physical-device installation, open **设备** (Devices) in Studio, click **准备设备** (Prepare device), and import the `build-profile.json5` that DevEco generates for `dev.vilox.mobile`. The app under test uses signing material that matches its own package name.

See [device signing setup](device-signing-setup.md) and [running Lab on physical devices](https://github.com/vilox-io/vilox-lab#physical-devices).

## Community examples and extension sources

[vilox-io/vilox-community](https://github.com/vilox-io/vilox-community) is a single extension repository. It provides the `json-tools` plugin, three reference case packages for the Lab application (logical ID `lab`, platform package IDs `dev.vilox.lab`), and the `sample-users` resource.
Start with [Unicode nickname input](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-login-unicode) and [dialog confirmation](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-overlay-dialog). [Dataset login](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-dataset-login) declares a relative resource dependency on `sample-users`.

The **扩展** (Extensions) page in Studio has four tabs, **插件** (Plugins), **用例包** (Case packages), **资源** (Resources), and **来源** (Sources), and shows available entries and installation state for the current workspace. Switch to a workspace that contains the Lab application, open **扩展 → 来源**, and click **接入 Vilox 社区** (Connect Vilox Community). Studio adds or reuses one read-only `repository` source with ID `vilox-community`, repository `https://github.com/vilox-io/vilox-community.git`, ref `main`, and the repository root as its directory. That one source discovers `plugins/`, `cases/`, and `assets/` together.

- Extension sources are stored per workspace. Connecting only modifies the current workspace's source configuration, does not create sources in other workspaces, and does not change the current workspace's default publishing target. A single `repository` source discovers plugins, case packages, and resources together. Adding it once makes them visible in the current workspace's corresponding tabs. Switching workspaces switches to that workspace's own sources and installation state. Installing a plugin, installing a case package, or mounting a resource also updates only the current workspace.
- Under **扩展 → 用例包** (Extensions → Case packages), browse case packages from sources configured in the current workspace. Package visibility is matched by `case.json` `app.id` against logical application IDs in the current workspace. The community packages declare `app.id` as `lab`, matching the Lab application's standard logical ID. Use logical ID `lab` and set its Android, iOS, and HarmonyOS package or bundle IDs to `dev.vilox.lab`. The application's platform targets supply the actual package or bundle ID on a device. The install preview expands relative dependencies in the Engine. Installing `lab-dataset-login` automatically plans and mounts the `sample-users` resource, so you do not need to install the resource separately or bind it by hand.
- Install `json-tools` under **扩展 → 插件 → 插件市场** (Extensions → Plugins → Plugin marketplace) for the current workspace. You can also inspect `sample-users` under **扩展 → 资源** (Extensions → Resources) or mount it in the current workspace.
- Default publishing targets are stored per workspace. `catalog.caseSource.get/set` (CLI: `vilox catalog case-source get/set`) only reads and writes the current workspace's default target. You can set or clear it under **扩展 → 来源 → 用例发布** (Extensions → Sources → Case publishing). It does not control discovery or installation. When publishing a case, you can explicitly choose any other source in the current workspace that allows case publishing.

The same setup is available through the CLI. The `--kind repository` source below scans plugins, cases, and resources in one repository or local path. Replace `WORKSPACE_ID` with the target workspace's `workspaceId` from `vilox workspace list`. The command only modifies that workspace and does not change its default publishing target.

Before saving, use `vilox catalog source preview` with the same arguments as `catalog source add` to inspect the commit, entry counts and scan problems.

```sh
vilox catalog source add --workspace WORKSPACE_ID \
  --source-id vilox-community \
  --kind repository \
  --repository https://github.com/vilox-io/vilox-community.git \
  --ref main \
  --name "Vilox Community"
vilox catalog sources --workspace WORKSPACE_ID
```

MCP exposes the same operations through the `vilox_catalog` tool. Every `catalog.*` action requires a workspace context. When multiple workspaces are accessible, pass `workspaceId` at the top level of each call, including `source.add`, or use `application` to resolve the owning workspace. With a sole accessible workspace, the Engine selects it automatically. The selector is never reused by a later call. Every plugin operation requires a workspace. Manage and bind local accounts in Studio or the CLI. The plugin version selected in the workspace defines the account fields. See [Extension sources and install plans](catalog-sources.en.md) for the full CLI and MCP mapping, dependency planning, update checks, and installation workflows.

For other versions, use the documentation from the matching release tag.

## Tutorials and help

- [Record and write cases](writing-cases.md) · [Set capture URLs, trust the CA, and create Mocks](capture-and-mock.md) · [Connect CLI and MCP](cli-and-mcp.md)
- [Documentation index](index.md) · [Troubleshooting and error codes](troubleshooting.md) · [GitHub Issues](https://github.com/vilox-io/vilox/issues)
