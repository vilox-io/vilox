# Vilox Lab

Lab is the repository's controlled test fixture: three platform demo apps,
one deterministic backend and the `.vilox.ts` cases used to verify Engine,
Worker and device executors. It is an internal demo input, not a Vilox product
or product requirement.

## Build the demo apps

Android Release fixture:

```sh
.toolchains/gradle-8.13/bin/gradle -p lab/app/android :app:assembleRelease --no-daemon
```

The APK is `lab/app/android/app/build/outputs/apk/release/app-release.apk`.
For WebView debugging acceptance, build `:app:assembleWebviewAcceptance`; the
output is `lab/app/android/app/build/outputs/apk/webviewAcceptance/app-webviewAcceptance.apk`.

iOS and Harmony projects live under `lab/app/ios` and `lab/app/harmony`; build
them with the platform SDK used by the corresponding device. Deployment target
expectations are Android 8/API 26, iOS 16 and Harmony API 20.

## Run cases

Use an existing workspace rooted at `lab/` and exact device IDs. Case paths are
relative to that workspace root, so every Lab case starts with `tests/`.
The runner builds and starts the backend, configures capture for
`lab.vilox.test` in that workspace, then stops the backend when the run ends.
It keeps the backend CA in `~/.vilox/lab` across runs. The stable hostname
follows the devices' regular system proxy path. Vilox maps that hostname to
the backend on the Mac's loopback interface. See [server/README.md](server/README.md)
for the listener and certificate details.

```sh
python3 lab/run.py --workspace WORKSPACE_ID \
  --device ANDROID_ID --device HARMONY_ID --device IOS_SIM_ID \
  --output /absolute/new-output/new-run.json \
  --case tests/forms.vilox.ts --case tests/ui.vilox.ts --case tests/readiness.vilox.ts \
  --case tests/network.vilox.ts --case tests/hybrid.vilox.ts \
  --case tests/lifecycle.vilox.ts --case tests/shop.vilox.ts \
  --case tests/components.vilox.ts
```

The runner invokes `vilox run start --wait`, prints its JSON and writes it to
`--output`. It exits zero when the run passes.

## Checks

Offline protocol and author checks:

```sh
go -C lab/server test ./...
python3 lab/app/ios/tests/check-grpc.py
node lab/check.mjs
```

These checks use ephemeral local peers or fixture inputs. They do not install
the Lab app, contact a device, or prove capture on a real target.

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
- HarmonyOS emulator: Engine maps a fixed HDC reverse port. Enter
  `127.0.0.1:<port>` once in the emulator WLAN proxy settings.
- Android, HarmonyOS and iPhone physical devices: enter `<Mac LAN IP>:<port>`
  in the device's network proxy settings. Use the address in `vilox device list`.

The HarmonyOS emulator reverse mapping exists only while capture is active;
Engine removes it when capture stops or closes. The saved WLAN proxy entry then
points at a closed device-side route until the next capture session.

The exact HarmonyOS WLAN proxy menu path is not confirmed in the available
official material. Open the WLAN settings for the connected network and use the
proxy entry shown by that system build; do not assume a version-specific menu
path.

See [COVERAGE.md](COVERAGE.md) for the scene matrix and the distinction
between interaction, decoder state, pixel evidence and visual/model review.
