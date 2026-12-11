<div align="center">

<img src="docs/brand/vilox-icon.png" width="72" height="72" alt="">

# Vilox

**A local workbench for testing Android, iOS, and HarmonyOS apps.**

Run an app flow on a device or simulator, reproduce it with controlled network
responses, and see which step failed with the screenshots, logs, and traffic
from that run.

[简体中文](README.zh-CN.md) · [Install](#install) · [Quickstart](#quickstart) · [Documentation](#documentation) · [Contributing](CONTRIBUTING.md)

</div>

## What you can do

- **Exercise a real app.** Install and launch an app, inspect its UI, and record interactions or write TypeScript cases with `@vilox/test`.
- **Control network conditions.** Capture traffic through the platform's system proxy, configure HTTPS trust explicitly, and create Mock rules from captured traffic or in a case.
- **Investigate failures.** Inspect run steps, screenshots, UI trees, logs, and traffic summaries. Import a reproduction bundle in another workspace to bring in its cases and Mock files. Prepare the matching app and select target devices for a new run.
- **Use the same tools from an AI host.** Connect over MCP or call the CLI to run checks and read evidence. Studio's task conversation can also carry out mobile verification using the same Engine.

The local Runtime includes the Engine, the CLI, the MCP server, the test
Worker, the device executors, and the browser-based Studio. The CLI, MCP
clients, and Studio use the same Engine and workspace files.

### Studio run results

In this [Vilox Lab](lab/README.md) run, 22 cases passed on each of three
simulators (Android, HarmonyOS, and iOS), for 66 passing results. Selecting a
cell opens its steps with expected and observed values.

![Vilox Studio with a three-platform Lab run matrix and the selected case's assertion results](docs/images/studio-lab-run-matrix.webp)

## Install

### Install a release

On an Apple silicon Mac with OpenSSL 3 or newer on `PATH`:

```sh
brew install openssl@3
export PATH="$(brew --prefix openssl@3)/bin:$PATH"
curl -fsSL https://raw.githubusercontent.com/vilox-io/vilox/main/scripts/install.sh | sh
```

Use `VILOX_VERSION` to select a specific release or `VILOX_BIN` to choose the
CLI destination directory. The default destination is `$HOME/.local/bin`; if
the installer prints a PATH hint, add it before continuing:

```sh
export PATH="$HOME/.local/bin:$PATH"
```

After installation, run:

```sh
vilox version
vilox web open
```

To move to a newer Vilox release later, run `vilox update`. The CLI downloads
the signed release for the current machine, verifies the publisher signature,
and replaces the installed runtime in place. See the
[release installation and migration guide](packaging/upgrade.md) for the full
update model.

For migration and update details, see the
[release installation and migration guide](packaging/upgrade.md#install-from-github-releases).

### Build from source

The development build targets an Apple silicon Mac. Prepare Go 1.26,
Python 3.12 or newer, JDK 17, and Xcode with the iOS Simulator SDK. Install the
Android SDK with Platform 36, Build Tools 36.0.0, and Platform Tools.

For the HarmonyOS executor, install DevEco Studio and make one OpenHarmony SDK
available to the build. The build resolves the SDK in this order: the
`OHOS_BASE_SDK_HOME` environment variable, a locally installed DevEco or
OpenHarmony SDK, and finally the repository-pinned copy under
`.toolchains/ohos-sdk-26`. Point `OHOS_BASE_SDK_HOME` either at the SDK root
(`/path/to/sdk`) or at a specific API directory (`/path/to/sdk/26.0.0`); both
spellings are accepted and normalized for the build.

Vilox ships an unsigned Android APK, unsigned HarmonyOS HAPs, and an unsigned
iOS physical-device Runner. Device preparation handles signing on your Mac.
Use the Android SDK Build Tools and JDK to prepare Android. Use the device
owner's development signing material to prepare a physical iOS or HarmonyOS device. See
[Device setup](docs/devices.md) and
[Device signing setup](docs/device-signing-setup.md).

From the repository root, set `ANDROID_HOME` to your Android SDK and run:

```sh
export ANDROID_HOME="$HOME/Library/Android/sdk"
python3 scripts/prepare-node.py
python3 scripts/prepare-gradle.py
python3 third_party/scrcpy/build.py \
  --gradle third_party/scrcpy/source/gradlew \
  --android-sdk "$ANDROID_HOME"
python3 packaging/plugin.py build \
  --output .checks/plugin-candidate --unsigned
python3 packaging/plugin.py install-cli \
  --plugin .checks/plugin-candidate/plugin --destination "$HOME/bin/vilox"
export PATH="$HOME/bin:$PATH"
vilox version
vilox web open
```

An unsigned development build has a different macOS code-signing identity from
a signed release. If installation or update reports
`RUNTIME_SIGNING_IDENTITY_CHANGED`, follow the
[development-runtime migration steps](packaging/upgrade.md#migrate-a-development-runtime)
instead of deleting Studio data.

You can reuse the candidate output path. The build replaces that directory,
so keep files you want to retain elsewhere.
`vilox web open` starts the local Engine on demand and opens Studio in your browser.

## Quickstart

Start an Android emulator and use a debug APK whose package name and first
screen text you know. Register a directory for the APK, cases, and run results.

```sh
mkdir -p "$HOME/vilox-demo/cases"
cp /absolute/path/to/app-debug.apk "$HOME/vilox-demo/app-debug.apk"
vilox workspace create --root "$HOME/vilox-demo" --name demo
vilox device list
```

Replace `WORKSPACE_ID` and `DEVICE_ID` with the returned IDs, and set the
Android package name for your app.

```sh
export VILOX_WORKSPACE=WORKSPACE_ID
vilox workspace update --apps '{"android":"com.example.app"}'
vilox device prepare --device-id DEVICE_ID
vilox app install --device-id DEVICE_ID --path app-debug.apk
```

Save this as `cases/example.vilox.ts` in the workspace. Replace `Home` with text
that the app displays when it launches.

```ts
import { expect, test } from '@vilox/test';

test('Shows the home screen', { timeoutMs: 60000 }, async ctx => {
  await ctx.app.launch();
  await ctx.ui.observe();
  await expect(ctx.ui.getByText('Home'), 'Home screen text').toBeVisible();
});
```

Check the case.

```sh
vilox case check --path cases/example.vilox.ts
```

Once the check returns `"ok": true`, run the case and open Studio.

```sh
vilox run start --cases '["cases/example.vilox.ts"]' --device-ids '["DEVICE_ID"]' --wait
vilox web open
```

In Studio, select the `demo` workspace. Open **Runs** (运行) and find the
`runId` returned by the CLI to review its steps and results. To start with a
demo app, [Vilox Lab](lab/README.md) provides sample apps, a local test backend,
and runnable cases.

## Capture and Mock

In Studio, open **Capture** (抓包), select a prepared device, and click **Start** (开始).
Vilox sets the Android system proxy and fills in the Wi-Fi proxy address and
port on HarmonyOS devices and physical iPhones. During iOS Simulator capture,
Vilox temporarily routes Mac system proxy traffic through the Engine.
To inspect HTTPS traffic, install and trust the Vilox CA. See the
[capture guide](docs/capture-and-mock.md) for the exact platform behavior. Use
a captured response as the starting point for a Mock rule, or declare a rule
with `ctx.net.mock()` to apply it only during a case run on that device.

In this Lab run, the iOS simulator displays `REST: Mock item` after the case
replaces the REST response.

![Vilox Studio showing an iOS simulator screenshot where the Lab app displays the mocked REST item](docs/images/studio-lab-mock-response.webp)

## CLI and MCP

Use `vilox help` or `vilox help run start` to see commands and parameters.
The MCP server runs over stdio.

```sh
vilox mcp
```

Use the absolute CLI path in the host configuration when the host has a
separate `PATH`. See the [CLI and MCP guide](docs/cli-and-mcp.md) for examples.

## Documentation

| Guide | What it covers |
| --- | --- |
| [Documentation index](docs/index.md) (简体中文) | Onboarding, guides, and troubleshooting |
| [Device setup](docs/devices.md) | Emulator, simulator, and physical device setup |
| [Device signing setup](docs/device-signing-setup.md) | Android local signing and physical iOS and HarmonyOS device setup |
| [Writing cases](docs/writing-cases.md) | The test API, recording, and assertions |
| [Capture and Mock](docs/capture-and-mock.md) | Proxies, certificates, traffic, and Mock rules |
| [Catalog sources](docs/catalog-sources.md) | Git sources behind the plugin, case, and resource markets; none ship by default, so an empty market is not a fault |
| [Vilox Lab](lab/README.md) | Sample apps and device acceptance cases |
| [API reference](contracts/generated/operations.md) | Engine methods, CLI commands, and MCP tools |
| [Repository layout](docs/repository-layout.md) | Purpose of the package manifest, MCP config, skills, agent instructions, and build directories |

## Contributing

Bug reports, docs improvements, and pull requests are welcome. For a bug,
include the Vilox version, device platform, and steps to reproduce it. See the
[contribution guide](CONTRIBUTING.md) for local checks and device validation.

## License

Vilox is licensed under the [MIT License](LICENSE). See [NOTICE](NOTICE) for
third-party components and additional license information.
