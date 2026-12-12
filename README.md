<div align="center">

<img src="docs/brand/vilox-icon.png" width="72" height="72" alt="">

# Vilox

**Test Android, iOS, and HarmonyOS apps on your Mac.**

Run a flow on a simulator or phone. Open a step in Studio to compare what the
app displayed with what the test expected, alongside screenshots, logs, and traffic.

[简体中文](README.zh-CN.md) · [Install](#install) · [Quickstart](#quickstart) · [Community examples](#community-examples) · [How-to guides](docs/index.md#功能指南) · [Help](docs/troubleshooting.md)

</div>

<a name="install-a-release"></a>

## Install

Install the [GitHub release](https://github.com/vilox-io/vilox/releases) on
an **Apple silicon Mac**. If you already have **OpenSSL 3** or newer on
`PATH`, start at `curl`. Existing standalone CLI users should follow the
[one-time migration](#updates).

```sh
brew install openssl@3
export PATH="$(brew --prefix openssl@3)/bin:$PATH"
curl -fsSL https://raw.githubusercontent.com/vilox-io/vilox/main/scripts/install.sh | sh
export PATH="${VILOX_BIN:-$HOME/.local/bin}:$PATH"
vilox version
vilox web open
```

`vilox version` shows the CLI and installed runtime versions. `vilox web open`
starts the local Engine on demand and opens Studio in your browser.
For development, see [Build from source](#build-from-source).

## Quickstart

The installer on `main` downloads the latest stable GitHub release, currently
**v0.0.9**. [Run your own Android APK](#use-your-own-app) or
[inspect a recorded Lab run](#studio-run-results).

**0.1.0 is the source version.** It adds the community shortcut and the Lab
home screen. The next release will include the example workspace. For a
[local build](#build-from-source), include it with `--example-workspace DIR`.

### Run the Lab example

1. Start one simulator in Android Studio (`adb`, SDK Build Tools, JDK 17), Xcode (iOS Simulator runtime), or DevEco Studio (`hdc`).
2. On the **Lab** workspace home screen, select the simulator and click **运行示例** (Run example). Vilox prepares the device executor and installs the Lab app as needed.
3. In the run details, check the assertion. The [case](lab/example/first-run.ts) enters `Vilox` on the login form and checks for exactly `Nickname: Vilox`.

The case runs offline without a model, Lab server, or capture certificate.
**查看示例报告** (View example report) previews an [Android screenshot](studio/public/lab-nickname.jpg)
and assertion without starting a run or using a device. **使用自己的 App**
(Use your own app) opens the new workspace dialog.

### Studio run results

This separate [Vilox Lab](lab/README.md) run shows 22 cases on three simulators.
Click a cell to see its steps. The selected Android assertion shows both the
expected and observed text, `Bio: 2000/2000`.

![Studio shows 66 passing results across Android, HarmonyOS, and iOS simulators and the selected text assertion](docs/images/studio-lab-run-matrix.webp)

## Use your own app

Start an Android emulator and prepare a debug APK with a known package name
and a visible label on its first screen. Android preparation uses `adb`,
Android SDK Build Tools, and JDK 17 to sign the device executor locally.

<details>
<summary>Install the APK and check the first screen from the CLI</summary>

Use a new workspace directory and replace the source path with your APK.

```sh
mkdir -p "$HOME/vilox-demo/cases"
cp /absolute/path/to/app-debug.apk "$HOME/vilox-demo/app-debug.apk"
vilox workspace create --root "$HOME/vilox-demo" --name demo
vilox device list
```

Replace `WORKSPACE_ID` and `DEVICE_ID` with the returned `workspaceId` and
`deviceId` throughout. Replace `com.example.app` with your APK's package name.

```sh
export VILOX_WORKSPACE=WORKSPACE_ID
vilox workspace update --apps '{"android":"com.example.app"}'
vilox device prepare --device-id DEVICE_ID
```

Once preparation returns `"ok": true`, install the APK from the workspace.

```sh
vilox app install --device-id DEVICE_ID --path app-debug.apk
```

Save this as `$HOME/vilox-demo/cases/example.vilox.ts`. Replace `Home` with
the exact text of a unique label on the first screen.

```ts
import { expect, test } from '@vilox/test';

test('Shows the home screen', { timeoutMs: 60000 }, async ctx => {
  await ctx.app.launch();
  await ctx.ui.observe();
  await expect(ctx.ui.getByText('Home'), 'Home screen text').toBeVisible();
});
```

```sh
vilox case check --path cases/example.vilox.ts
```

When the check returns `"ok": true`, run the case.

```sh
vilox run start --cases '["cases/example.vilox.ts"]' --device-ids '["DEVICE_ID"]' --wait
```

Look for `result.status` equal to `passed`. In Studio, select **demo → 运行**
(Runs) and use `result.runId` to find the steps and screenshots.

</details>

For a phone, follow [device setup](docs/devices.md) and the
[signing guide](docs/device-signing-setup.md). The release ships unsigned
device executors. An iPhone needs your Apple Development identity and a
profile for your team's explicit Runner Bundle ID covering that phone.
For a first HarmonyOS install, choose **准备设备** in Studio and import the
DevEco `build-profile.json5` for `dev.vilox.mobile`. Your app needs its own
matching signing material.

## Community examples

[vilox-io/vilox-community](https://github.com/vilox-io/vilox-community)
has three cases for the Lab app (`dev.vilox.lab`).

- [Unicode input](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-login-unicode) checks a nickname with CJK characters and emoji.
- [Dialog interaction](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-overlay-dialog) locates a dialog and checks the confirmation result.
- [Dataset login](https://github.com/vilox-io/vilox-community/tree/main/cases/lab-dataset-login) reads a nickname from the `sample-users` resource.

In a **0.1.0 source build**, select your Lab workspace and open
**设置 → 目录源 → 接入 Vilox 社区** (Settings → Catalog sources → Connect to Vilox Community).
Studio adds or reuses three read-only sources on `main` for plugins (`plugins/`),
cases (`cases/`), and resources (`assets/`). It binds `vilox-community-cases`
only if the selected workspace has no case source. Install plugins separately
from the marketplace.

On **v0.0.9**, [add the sources manually](https://github.com/vilox-io/vilox-community#use-this-repository-as-a-catalog-source)
and select the case source under [用例中心绑定](docs/catalog-sources.md#用例中心绑定).

## Capture and Mock

Choose the URLs to capture and [set up the proxy and HTTPS trust](docs/capture-and-mock.md)
for your device. In **抓包** (Capture), select the prepared device and click
**开始** (Start). Turn a response into a Mock rule or use `ctx.net.mock()` in
a case. In this Lab run the iOS Simulator displays `REST: Mock item`.

![Vilox Studio showing an iOS simulator screenshot where the Lab app displays the mocked REST item](docs/images/studio-lab-mock-response.webp)

## Documentation

- [Step-by-step tutorial](docs/quickstart.md) · [Record and write cases](docs/writing-cases.md) · [Capture and Mock](docs/capture-and-mock.md) · [All guides](docs/index.md) (简体中文)
- [CLI and MCP](docs/cli-and-mcp.md) · [API reference](contracts/generated/operations.md) · [Repository layout](docs/repository-layout.md)
- [Troubleshooting](docs/troubleshooting.md) · [GitHub Issues](https://github.com/vilox-io/vilox/issues)

Studio, the CLI, and MCP share a local Engine and workspace files. Use
`vilox help run start` for command options or `vilox mcp` for a stdio MCP host.

## Updates

The v0.0.8 and v0.0.9 installers copied a standalone CLI. Updating the runtime
can leave that CLI on its old version. To switch to the managed launcher on
`main`, set `VILOX_BIN` to an empty directory outside the runtime and
[rerun the official installer once](packaging/upgrade.md#migrate-a-standalone-cli-once).
Look for `installed with the managed launcher` in its output. Put the new
directory first on `PATH` and check `command -v vilox` and `vilox version`.

Use `vilox update` for future releases. Set your MCP host's command to the
launcher's absolute path with `mcp` as its argument. Restart the MCP process
after updating. For `ENGINE_HANDSHAKE_FAILED`, [check the CLI and Engine](docs/troubleshooting.md#engine_handshake_failed).

## Build from source

Building the full runtime on Apple silicon requires all three platform
toolchains. Install Go 1.26, Python 3.12+, JDK 17, Xcode with the iOS and
iOS Simulator SDKs, Android SDK Platform 36, Build Tools 36.0.0, Platform
Tools, and DevEco Studio with an OpenHarmony SDK. For a custom SDK location,
set `OHOS_BASE_SDK_HOME` to the SDK root or its API version directory.

From the repository root, adjust `ANDROID_HOME` for your installation.

```sh
export ANDROID_HOME="$HOME/Library/Android/sdk"
python3 scripts/prepare-node.py
python3 scripts/prepare-gradle.py
python3 third_party/scrcpy/build.py \
  --gradle third_party/scrcpy/source/gradlew \
  --android-sdk "$ANDROID_HOME"
```

Choose one build. The build replaces its `--output` directory.

**Standard development build** (without the Lab workspace)

```sh
python3 packaging/plugin.py build --output .checks/plugin-candidate --unsigned
```

**Development build with Lab** (new source only)

The [Lab build](lab/README.md#build-the-demo-apps) also needs Swift 6.1+ and
`xcodegen` on `PATH`. Package the three simulator apps and case in a new or empty
directory, then pass it to `build` with `--example-workspace DIR`.

```sh
export PATH="$PWD/.toolchains/gradle-8.13/bin:$PATH"
python3 lab/package-example.py --output .checks/lab-example
python3 packaging/plugin.py build --output .checks/plugin-candidate --unsigned \
  --example-workspace .checks/lab-example
```

Verify the candidate. If an Engine is running, let it finish its work with
`vilox engine stop --drain --wait` before installing.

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

Vilox is licensed under the [MIT License](LICENSE). See [NOTICE](NOTICE) for
third-party components and additional license information.
