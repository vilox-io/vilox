# Vela Run Harmony bridge

The ArkTS bridge in this directory is first-party Vela code. It calls the
HarmonyOS TestKit `Driver` API inside a Hypium test case; the host uses the
documented HDC and `uitest dumpLayout` commands for full hierarchy capture.
No upstream driver source or native UiTest extension is embedded.

`@ohos/hypium` 1.0.11 is an Apache-2.0 dependency, installed through OHPM and
compiled into the test HAP. Its license is included in the desktop notices.
The protocol and package lifecycle were checked against HMDriver's public
test-HAP pattern, but this implementation uses per-session ports, a random
token, bounded messages, no action replay, and release only of its own HDC
forwarding rule.

The simulator HAP pair is unsigned. A physical-device pair needs a device-
accepted signature for the same `dev.vela.run` bundle. Signing material must
not be included in the source tree or desktop package.
