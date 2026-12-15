# Vilox Lab

- **Studio example** — The [release workflow](../.github/workflows/release.yml)
  packages **1 offline case** and three simulator apps.
  The offline example does not call a model. For a
  [source build](../README.md#build-from-source), opt in with
  `--example-workspace DIR`, then
  [run the example](../README.md#run-the-lab-example) in Studio's **Lab** workspace.
- **Source Lab** — This repository contains **65 cases** across 13 files
  (57 main cases and 8 in `tests/acceptance/`). One check in
  `tests/components.vilox.ts` uses a vision model to compare two screenshots.

## Run cases

Clone the repository and run the commands below from `lab/`. On an Apple
silicon Mac, use the `vilox` CLI from your [release](../README.md#install) or
[candidate](../CONTRIBUTING.md#verify-device-behavior), Python 3.12+ and Go 1.26
for the local backend. Prepare only the tools for your target.

| Target | Tools for the Lab app and device |
| --- | --- |
| Android 8+ (API 26) | JDK 17, `gradle` 8.13 on `PATH`, Android SDK (`ANDROID_HOME`) with Platform 36, Build Tools 36.0.0 and Platform Tools (`adb`). For automatic CA installation, choose an emulator image that supports `adb root`. |
| iOS 16+ | Xcode with Swift 6.1+, `xcodegen` on `PATH` and an iOS Simulator runtime for simulator runs |
| HarmonyOS API 20+ | DevEco Studio, HarmonyOS SDK 26 and `hdc`. Set `OHOS_BASE_SDK_HOME` for a custom SDK location. |

### Register this Lab directory

Start one simulator or emulator, or connect a phone. If you ran the packaged
Android example, create and start a fresh emulator in **Android Studio → Device Manager**.
Use its `deviceId` throughout. Both APKs use `dev.vilox.lab`, so different CI
and local debug keys can cause `INSTALL_FAILED_UPDATE_INCOMPATIBLE`.

Register this `lab/` directory once as **Vilox Lab**. `run.py` requires this
exact root. The bundled **Lab** workspace lives in a separate directory.
`apps` selects the app IDs, [vilox.config.ts](vilox.config.ts) supplies build
paths and `backendOrigins` allows the local control endpoint.
For an iPhone, set `ios:physical` to the bundle ID you sign for Lab.

```sh
vilox workspace create --json "$(python3 -c '
import json, os
print(json.dumps({
    "root": os.getcwd(), "name": "Vilox Lab",
    "apps": {
        "android": "dev.vilox.lab", "harmony": "dev.vilox.lab",
        "ios:simulator": "dev.vilox.lab", "ios:physical": "dev.vilox.lab"
    },
    "backendOrigins": ["http://127.0.0.1:8787"]
}))
')"
vilox device list
```

Replace `WORKSPACE_ID` and `DEVICE_ID` below with `workspaceId` and `deviceId`
from these commands. For an existing workspace, use `vilox workspace list` to
check the exact `root` and `backendOrigins`. To fix `WORKSPACE_APP_NOT_DECLARED`,
use `vilox --workspace WORKSPACE_ID workspace update --apps 'APP_MAP'`,
replacing `APP_MAP` with the complete `apps` object above.

### Configure the vision model

For the full suite, select your **Vilox Lab** workspace in Studio. Under
**Settings → Model**, add a connection that supports images and choose
**Set as vision model** from its menu. Check `bindings.vision` with
`vilox --workspace WORKSPACE_ID model get` if the comparison reports
`MODEL_CAPABILITY_NOT_CONFIGURED`.

To bind an existing connection from the CLI, use the `connectionId` from
`model get` with `vilox --workspace WORKSPACE_ID model set --bind-vision CONNECTION_ID`.

### Prepare the device and capture CA

For a phone, check the [signing steps](#physical-devices) first.
Prepare each target again after changing the Runtime or losing its session.

On a new HarmonyOS emulator, open **Settings → WLAN**. Select the built-in
virtual network (for example, `VirtWifi` on HarmonyOS 6.1.1) and wait for
**Connected**. **Open** describes the network's security. Capture needs an
active connection and reports `HARMONY_WLAN_CONNECTED_ROW_NOT_FOUND` if it
cannot find one.

On each new simulator, install the Vilox CA once before preparing the device.
This avoids restarting Android instrumentation when `adb root` restarts
the emulator's ADB daemon.

```sh
vilox --workspace WORKSPACE_ID capture ca --device-id DEVICE_ID
vilox device list
vilox --workspace WORKSPACE_ID device prepare --device-id DEVICE_ID
```

Check for `{"ok":true}`. If `ok` is false, read `reason` before continuing.
Check `ca.status` in the device list. `needs_setup` blocks capture. With
`unknown`, verify [trust on the device](../docs/capture-and-mock.md#ca).

On a physical phone, prepare after signing, run `capture ca`, then trust the
certificate manually in the platform settings.

### iOS software keyboard visibility

Only cases that assert `keyboardVisible` need this setup. Ordinary UI
interaction does not. In Xcode 27, open **Device Hub → Device → Keyboard** and
turn off **Simulate Hardware Keyboard**. When an input is focused, use
**Toggle Software Keyboard** as needed.

### Run one file on one device

```sh
lab_output="$(mktemp -d)/run.json"
python3 run.py --workspace WORKSPACE_ID --device DEVICE_ID \
  --case tests/network-variants.vilox.ts --output "$lab_output"
```

Use a new output path in an existing directory for each run. `run.py` builds
the selected apps, starts the [backend](server/README.md) on `127.0.0.1:8787`,
configures capture for `lab.vilox.test` and stops the backend when done.
The Engine installs declared builds when the app is missing or the version
differs. Repeat `--device` and `--case` in one invocation to share the backend.
Case paths start at `lab/`.

### Run all cases on three simulators

From `lab/`, run all 13 files in one invocation to share the backend.
In Bash or Zsh, this selects 65 cases per simulator for 195 cells in total.

```bash
lab_output="$(mktemp -d)/run.json"
cases=()
for file in tests/acceptance/*.vilox.ts tests/*.vilox.ts
do
  cases+=(--case "$file")
done
python3 run.py --workspace WORKSPACE_ID \
  --device ANDROID_SIM_DEVICE_ID \
  --device HARMONY_SIM_DEVICE_ID \
  --device IOS_SIM_DEVICE_ID \
  "${cases[@]}" --output "$lab_output"
```

The runner prints the `vilox run start --wait` response and saves it to
`$lab_output`. It exits zero only when the result status and aggregate matrix
are `passed`, evidence is complete, and `cleanupErrors` is empty. Use
`result.runId` as `RUN_ID`.

```sh
vilox --workspace WORKSPACE_ID run get --run-id RUN_ID
vilox version
```

`result.cells` contains one row per attempt. Each attempt lives at
`runs/RUN_ID/CASE_ID/DEVICE_ID/attempts/NNN/`, with screenshots, interface
trees, attachments, `steps.jsonl`, and `flows.jsonl`. Each device batch
uses one log stream. Check `device-log-status.json` for `recorded`, `empty`,
`unsupported`, or `failed` and an optional diagnostic code. Completed logs
are stored as `device.log` or `device.log.gz`. Studio reads both directly.
`blocked`, `unstable`, and `interrupted` are terminal failure results.
`evidenceIncomplete` and any `cleanupErrors` item prevent acceptance even when
the case verdict passed. Each cleanup item is
`{deviceId, resource, code}`, where resource is `app`, `webview`, `session`, or `capture`.
Repeated attempts are numbered from `001` without gaps.

Report step timing across all recorded attempts:

```sh
python3 speed.py runs/RUN_ID
```

Report the tested commit, platform, device kind, case file, `result.runId`
and outcome. Include `runtime.version` and `runtime.buildId` from `vilox version`.
For a failure include the aggregate verdict, affected attempt, and `reason`.
Include `cleanupErrors` or incomplete-evidence findings when present.
If setup failed before a run started, share the failing command and sanitized
error.

### Physical devices

Connect the phone to a network that can reach the Mac's capture proxy.

- **Android** uses a local signing key for the Vilox device package and Gradle's
  debug key for Lab. Install `Download/vilox-ca.crt` in Settings after `capture ca`.
- **iPhone** needs a [signed Runner](../docs/device-signing-setup.md#part-1--ios-physical-device).
  Run `xcodegen generate --spec app/ios/project.yml`, open `app/ios/ViloxLab.xcodeproj`
  in Xcode, then sign and install Lab with your team. `run.py` uses that
  installed app and skips the iPhone build.
  Transfer the CA from the returned `file`, install the profile and enable full trust.
- **HarmonyOS** uses [Studio's first install](../docs/device-signing-setup.md#first-install-in-studio)
  with DevEco's `../device/harmony/build-profile.json5` for `dev.vilox.mobile`.
  For the Lab HAP, configure [app signing](../docs/device-signing-setup.md#signing-an-application-under-test)
  with `harmony.profiles["dev.vilox.lab"]` and its matching certificate and key.

## Build the demo apps

For a manual build, use the command for your target. Pass `--no-build` to
`run.py` only when the declared artifacts are current.

Android's debuggable Lab APK trusts the user CA store and enables WebView inspection.

```sh
gradle -p app/android :app:assembleWebviewAcceptance --no-daemon
```

For iOS Simulator, generate the project and build the app.

```sh
xcodegen generate --spec app/ios/project.yml
xcodebuild -project app/ios/ViloxLab.xcodeproj -scheme ViloxLab \
  -sdk iphonesimulator -destination 'generic/platform=iOS Simulator' \
  -derivedDataPath .checks/ios CODE_SIGN_IDENTITY=- DEVELOPMENT_TEAM= build
```

For HarmonyOS, use `--sdk` to override SDK discovery here or `--harmony-sdk`
when running `run.py`.

```sh
python3 app/harmony/build.py
```

## Checks

These checks run without a device. Choose the one for your change.

- Backend (Go 1.26) — `go -C server test ./...`
- iOS gRPC (Python, Swift, Node and OpenSSL) — `python3 app/ios/tests/check-grpc.py`
- TypeScript cases (npm and the packaged Worker) — set `VILOX_RUNTIME` to the
  directory containing `manifest.json`, `worker/` and `node/`. Find the active
  manifest in `~/Library/Application Support/dev.vilox.runtime/active.json`.

```sh
npm ci --prefix tests
"$VILOX_RUNTIME/node/bin/node" check.mjs "$VILOX_RUNTIME"
```

## Capture on devices

Lab apps use the system proxy and trust store. Android uses the global proxy
and `adb reverse` on emulators. If a phone ignores the global proxy, use
`proxy.address` from `vilox device list` in its Wi-Fi settings. iOS Simulator
temporarily uses the Mac's system proxy. Vilox drives Wi-Fi settings on iPhone
and HarmonyOS, with `hdc rport` for HarmonyOS emulators.

See [capture details](../docs/capture-and-mock.md) and the
[Lab coverage matrix](COVERAGE.md) for the evidence each scenario checks.
