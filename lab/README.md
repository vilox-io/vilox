# Vilox Lab

Lab is the acceptance fixture for Vilox. It includes three demo apps,
a deterministic backend and `.vilox.ts` cases for the Engine and device
executors. Run it against an installed Vilox release or a candidate Runtime
built from your change. Run the commands below from the `lab/` directory.

## Build the demo apps

Android network and WebView fixture, using Gradle 8.13 and Android SDK 36:

```sh
gradle -p app/android :app:assembleWebviewAcceptance --no-daemon
```

The APK is `app/android/app/build/outputs/apk/webviewAcceptance/app-webviewAcceptance.apk`.
This debuggable variant trusts the Vilox CA installed in Android's user trust
store and enables WebView inspection.

iOS simulator fixture, using Xcode and XcodeGen:

```sh
xcodegen generate --spec app/ios/project.yml
xcodebuild -project app/ios/ViloxLab.xcodeproj -scheme ViloxLab \
  -sdk iphonesimulator -destination 'generic/platform=iOS Simulator' \
  -derivedDataPath .checks/ios CODE_SIGN_IDENTITY=- DEVELOPMENT_TEAM= build
```

Harmony fixture, using DevEco Studio and the HarmonyOS SDK:

```sh
python3 app/harmony/build.py
```

The HAP is written to `app/harmony/entry/build/default/outputs/default/`.
If the HarmonyOS SDK is installed outside DevEco Studio, pass `--sdk` with
the path to that SDK. The build installs the local gRPC declaration package
before compiling ArkTS.
Use your local development signing configuration for installs that require it.
Minimum targets are Android 8/API 26, iOS 16 and Harmony API 20.

## Run cases

Register the `lab/` directory as a workspace and allow the fixture's local control endpoint.
Install the appropriate fixture App on each target device. For example, on
Android:

```sh
vilox workspace create --json "$(python3 -c '
import json, sys
print(json.dumps({"root": sys.argv[1], "name": "Vilox Lab",
                  "backendOrigins": ["http://127.0.0.1:8787"]}))
' "$PWD")"
vilox device list
vilox --workspace WORKSPACE_ID app install --device DEVICE_ID \
  --path app/android/app/build/outputs/apk/webviewAcceptance/app-webviewAcceptance.apk
```

Use that workspace ID and the exact device IDs to run tests. Case paths are
relative to the workspace root.
The runner builds and starts the backend, configures capture for
`lab.vilox.test` in that workspace, then stops the backend when the run ends.
It keeps the backend CA in `~/.vilox/lab` across runs. The stable hostname
follows the devices' regular system proxy path. Vilox maps that hostname to
the backend on the Mac's loopback interface. See [server/README.md](server/README.md)
for the listener and certificate details.

```sh
python3 run.py --workspace WORKSPACE_ID \
  --device ANDROID_ID --device HARMONY_ID --device IOS_SIM_ID \
  --output /absolute/new-output/new-run.json \
  --case tests/forms.vilox.ts --case tests/ui.vilox.ts --case tests/readiness.vilox.ts \
  --case tests/network.vilox.ts --case tests/hybrid.vilox.ts \
  --case tests/lifecycle.vilox.ts --case tests/shop.vilox.ts \
  --case tests/components.vilox.ts
```

The runner invokes `vilox run start --wait`, prints its JSON and writes it to
`--output`. It exits zero when the run passes. The run is also visible in the
same workspace in the Vilox web interface.

## Checks

Protocol and author checks run without device access. Set `VILOX_RUNTIME` to
the directory containing the installed or candidate Runtime's `manifest.json`,
`worker/` and `node/`. On macOS, the active installation's manifest path is in
`~/Library/Application Support/dev.vilox.runtime/active.json`.

```sh
go -C server test ./...
python3 app/ios/tests/check-grpc.py
npm ci --prefix tests
"$VILOX_RUNTIME/node/bin/node" check.mjs "$VILOX_RUNTIME"
```

The checks use the packaged author API and collector, ephemeral peers and
fixture inputs. Verify the native launch channel and real traffic by running
the cases on the device.

Capture requires the device or simulator to trust the Vilox capture CA in the
platform user trust store. Lab Apps use the same default system/user trust
model as ordinary Apps; they do not pin certificates or accept backend material
through launch arguments.

Capture also follows each platform's ordinary system-proxy path. The Lab Apps
receive no proxy launch argument and do not set a per-app proxy:

- Android emulator: Engine sets the Android global `http_proxy` and reverse
  forwarding for the capture session.
- iOS simulator: Engine sets the Mac system proxy while capture is active and
  restores it afterwards.
- HarmonyOS emulator and physical devices: Engine drives the system WLAN proxy
  through UiTest. Emulator traffic reaches the Mac through a fixed HDC reverse
  port, and Engine fills `127.0.0.1:<port>` inside the device; physical devices
  use the Mac LAN address directly.
- Android physical devices: Engine writes the Android global `http_proxy`, but
  ordinary apps may not read it (Android 10+ commonly uses the Wi-Fi network's
  proxy). If traffic does not appear, enter `<Mac LAN IP>:<port>` manually in
  the Wi-Fi proxy settings. Use the address in `vilox device list`.
- iPhone physical devices: Engine drives Settings → Wi-Fi → current network →
  Configure Proxy through the prepared runner and writes the device-specific
  capture address shown in `vilox device list`.

The HarmonyOS emulator reverse mapping exists only while capture is active;
Engine removes it when capture stops or closes. Engine also drives the WLAN
proxy back to `None` when capture stops normally. An abnormal Engine exit can
leave the proxy or reverse route behind; the next capture start re-drives the
settings.

See [COVERAGE.md](COVERAGE.md) for the scene matrix and the distinction
between interaction, decoder state, pixel evidence and visual/model review.
