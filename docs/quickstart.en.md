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
This guide follows `main`. The installer downloads the latest public stable release. For version-specific steps, use the matching release tag.

The release bundle includes a Lab workspace. In Studio you can [run the example](#run-the-example), preview its report, or [connect the community extension source](#community-examples-and-extension-sources). When you [build from source](../README.md#build-from-source), package the example separately first and add it to the development bundle with `--example-workspace DIR`.

To upgrade or migrate an existing installation, see [Updates](../README.md#updates).

## Prepare a simulator

You only need one simulator to run the example. Use any platform whose toolchain is already installed.

| Platform | Where to start it | Tools Vilox uses |
| --- | --- | --- |
| Android | Android Studio → Device Manager | `adb` from Android SDK Platform Tools, Build Tools, and JDK 17. Vilox generates the executor signing key locally on first preparation. |
| iOS | Xcode → Open Developer Tool → Simulator | Xcode `simctl` and an installed iOS simulator runtime. |
| HarmonyOS | DevEco Studio → Device Manager | `hdc` from the HarmonyOS SDK. Set `OHOS_BASE_SDK_HOME` for a custom SDK location. |

On first use of a HarmonyOS simulator, wait for the system to finish booting, open the input method from any text field, and complete keyboard setup as you prefer. For Celia Keyboard, choose **Cancel** → **Use Basic mode**, select a keyboard layout and appearance, then tap **Done**. If the keyboard covers the input field and declares it occluded, the example can time out while entering the nickname. Check the screenshot from the failed step to confirm.

After starting a simulator, run `vilox device list` and verify that its `kind` is `simulator`. If the list is empty, inspect `failures` in the output and see the [device guide](devices.md).

## Run the example

Switch to the **Lab** example workspace in Studio and open **运行第一个示例** (Run your first example) on the home page. Vilox creates the example automatically only when the workspace list is empty. Existing projects are kept on upgrade or restart.

1. Select an idle simulator. If you just started it, click **刷新设备** (Refresh devices) to find it.
2. Click **运行示例** (Run example). Vilox prepares the executor on demand, installs the Lab app, and opens the run details.
3. Open a result cell and find the text assertion under **步骤** (Steps). The [test](../lab/example/first-run.ts) opens the login form and enters `Vilox`. Both the expected and actual values should read `Nickname: Vilox`.

This is an offline UI check. It does not need a configured model, a running Lab backend, or a capture CA.
If you have no device, **查看示例报告** (View example report) previews a [recorded Android emulator screenshot](../studio/public/lab-nickname.jpg) and its assertion without running the case or creating a run record. To review your own result, click **查看这次运行** (View this run) from the home run history, or open **运行** (Runs).

## Use your own app

This walkthrough uses an Android emulator and a debug APK. Prepare the [Android tools](#prepare-a-simulator), the APK package name, and a unique piece of text visible on the app's first screen.
Click **使用自己的 App** (Use your own app) on the Lab home page to create a workspace. The CLI steps below cover everything from workspace creation to reading results.

### Register a workspace

Choose a new directory and replace `/absolute/path/to/app-debug.apk` with the real path. Run the remaining commands in the same terminal.
If you already registered this directory in Studio, replace the `workspace create` command below with `vilox workspace list` and find the matching workspace by `root`.

```sh
vilox_demo_root="$HOME/vilox-demo"
mkdir -p "$vilox_demo_root/cases"
cp /absolute/path/to/app-debug.apk "$vilox_demo_root/app-debug.apk"
vilox workspace create --root "$vilox_demo_root" --name demo
vilox device list
```

### Prepare the device and install the APK

Replace `WORKSPACE_ID` with the returned `workspaceId` and every `DEVICE_ID` below with the emulator's `deviceId`. Replace `com.example.app` with the APK's actual package name.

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
vilox run start --cases '["cases/example.vilox.ts"]' --device-ids '["DEVICE_ID"]' --wait
```

### Read the results

`result.status` is the status of the entire run. The top-level `matrix` aggregates one row per case and device. Use `attempts`, `passedAttempts`, and `status` to inspect the verdict for a cell. `result.cells` keeps every execution attempt, so a later attempt does not overwrite the history of the same cell. In Studio, select the `demo` workspace, open **运行** (Runs), and find the record by `result.runId`.

You can also replace `RUN_ID` with `result.runId` and inspect the result in the terminal.

```sh
vilox run get --run-id RUN_ID
```

Run status `passed` means the test passed. `failed` means the test failed. `unstable` means the same cell has both passing and failing execution records. `blocked`, `interrupted`, `skipped`, and `cancelled` indicate a blocked precondition, interrupted execution, inapplicable platform, and user cancellation respectively. Also inspect `run.cleanupErrors` and `run.evidenceIncomplete`. A business `passed` status does not hide either field.

If a case fails, find the cell in the top-level `matrix`. Combine the complete `caseId`, including `#testId`, with `deviceId` using `/`. By default, triage reads the representative record for the cell. You can also pass an `attempt` from `result.cells`.

```sh
vilox run triage --run-id RUN_ID --cell-id 'CASE_ID/DEVICE_ID'
vilox run triage --run-id RUN_ID --cell-id 'CASE_ID/DEVICE_ID' --attempt 2
```

After fixing the source, rerun only the failed cells. By default, `reproduce` uses the source and bindings archived with the original run. `current` uses the current workspace. For a cross-machine rerun, the optional `deviceMap` explicitly maps original device IDs to local devices of the same platform and device kind. `cells` are selected by original device IDs.

```sh
vilox run rerun --run-id RUN_ID --cells '[{"caseId":"CASE_ID","deviceId":"DEVICE_ID"}]'
vilox run rerun --run-id RUN_ID --cells '[{"caseId":"CASE_ID","deviceId":"DEVICE_ID"}]' --mode current
```

A rerun returns a new `RUN_ID` and keeps the original run. To carry the source, configuration, and result evidence to another workspace, export a `.vilox.zip` reproduction bundle and import it there.

```sh
vilox run export --run-id RUN_ID
vilox run import --workspace TARGET_WORKSPACE --file path/to/run.vilox.zip
```

Import restores the archive under `runs/<fresh-local-ID>` and returns the local `runId` and the archive's `sourceRunId`. Pass that `runId` to `run.rerun`. Inline resources travel with the archive. Git references and plugins retain exact locks only, and the target must already have the locked content and plugin packages available. Import does not install plugins, start a rerun, or perform device operations. For fields and MCP mappings, see [CLI and MCP](cli-and-mcp.md#运行矩阵与历史).

## Manage workspaces and run history

Open the workspace menu in the upper-left corner and click **管理** (Manage) beside a project. When creating a workspace, choose **托管工作区** (Managed workspace) to let Vilox create the directory, or **已有目录** (Existing directory) to register a local project in place.

Before removing anything, check the project name, path, case files, and run count. A normal removal clears the registration, private settings, sessions, and live capture while preserving project files and run archives. A managed workspace can also be deleted permanently, including all cases, Mocks, pinned runs, and other files. External projects can delete selected run archives from run management. At least one workspace must remain.

```sh
vilox workspace create --name demo
vilox workspace list
vilox workspace preview --workspace-id WORKSPACE_ID
vilox workspace export --workspace-id WORKSPACE_ID
vilox workspace import --path /absolute/path/to/export.vilox-workspace.zip --name demo-copy
```

Workspace archives move cases, Mocks, and project configuration. On a new machine, reconfigure extension sources, plugin selections, resource bindings, secrets, signing material, and local app packages. To move evidence for a specific run, use `run export` above.

On **运行** (Runs), click a device column header to inspect progress, phase durations, and slow cases. Click **耗时** (Durations) to compare devices and **趋势** (Trends) to inspect historical variation. **管理** (Manage) in run history supports filtering, pinning, and bulk deletion. Pinning protects a run from automatic cleanup. Cancel the pin before deleting that run individually.

```sh
vilox --workspace WORKSPACE_ID run manage --action list
vilox --workspace WORKSPACE_ID run manage --action pin --run-ids '["RUN_ID"]'
vilox device groups --action save --name simulators --device-ids '["DEVICE_ID"]'
vilox device groups --action list
```

## Physical devices

Connect and prepare physical devices separately as described in the [device guide](devices.md). Physical-device executors in the release bundle are signed on your Mac. The example workspace includes only the simulator Lab app.

- Android uses the JDK and Android SDK Build Tools for signing. Later upgrades reuse the local key.
- iPhone requires an Apple development certificate and a development provisioning profile that matches your Runner Bundle ID and covers the target iPhone.
- For the first HarmonyOS physical-device installation, open **设备** (Devices) in Studio, click **准备设备** (Prepare device), and import the `build-profile.json5` that DevEco generates for `dev.vilox.mobile`. The app under test uses signing material that matches its own package name.

See [device signing setup](device-signing-setup.md) and [running Lab on physical devices](../lab/README.md#physical-devices).

## Community examples and extension sources

[vilox-io/vilox-community](https://github.com/vilox-io/vilox-community) is a single extension repository. It provides the `json-tools` plugin, three case packages for `dev.vilox.lab`, and the `sample-users` resource.
Start with [Unicode nickname input](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-login-unicode) and [dialog confirmation](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-overlay-dialog). [Dataset login](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-dataset-login) declares a relative resource dependency on `sample-users`.

The **扩展** (Extensions) page in Studio has four tabs, **插件** (Plugins), **用例包** (Case packages), **资源** (Resources), and **来源** (Sources). Select the Lab workspace, open **扩展 → 来源**, and click **接入 Vilox 社区** (Connect Vilox Community). Studio adds or reuses one read-only `repository` source with ID `vilox-community`, repository `https://github.com/vilox-io/vilox-community.git`, ref `main`, and the repository root as its directory. That one source discovers `plugins/`, `cases/`, and `assets/` together.

- If the current workspace has no case source binding, connecting automatically binds `vilox-community` as its case source. An existing binding is preserved. With no workspace selected, Studio only adds the extension source.
- Select and install cases under **扩展 → 用例包** (Extensions → Case packages). The install preview expands relative dependencies in the Engine. Installing `lab-dataset-login` automatically plans and mounts the `sample-users` resource, so you do not need to install the resource separately or bind it by hand.
- Install `json-tools` separately under **扩展 → 插件 → 插件市场** (Extensions → Plugins → Plugin marketplace). You can also inspect or mount `sample-users` directly under **扩展 → 资源** (Extensions → Resources).
- To rebind or unbind the case source, use **用例中心绑定** (Case center binding) under **扩展 → 来源** and choose a source or **未绑定** (Unbound).

You can perform the same setup with the CLI. Replace `WORKSPACE_ID` with the current workspace ID.

```sh
vilox catalog source add \
  --source-id vilox-community \
  --kind repository \
  --repository https://github.com/vilox-io/vilox-community.git \
  --ref main \
  --name "Vilox Community"
vilox catalog case-source set --workspace WORKSPACE_ID --source-id vilox-community
```

MCP exposes the same operations through the `vilox_catalog` tool with actions `source.add` and `caseSource.set`. Pass `workspaceId` at the top level for workspace actions. See [Extension sources and install plans](catalog-sources.en.md) for the full CLI and MCP mapping, dependency planning, update checks, and installation workflows.

For v0.0.9 and earlier, use the documentation from the matching release tag.

## Tutorials and help

- [Record and write cases](writing-cases.md) · [Set capture URLs, trust the CA, and create Mocks](capture-and-mock.md) · [Connect CLI and MCP](cli-and-mcp.md)
- [Documentation index](index.md) · [Troubleshooting and error codes](troubleshooting.md) · [GitHub Issues](https://github.com/vilox-io/vilox/issues)
