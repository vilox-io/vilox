# Device integration

Engine imports github.com/vilox-io/vilox-device from engine/go.mod. The Engine owns workspace and task admission, reporting and the operator-facing CLI and MCP. Device owns native schema generation, platform drivers, execution sessions and installation of locally signed executors.

## Work across both repositories

With adjacent checkouts, create a local workspace in their parent. Use a workspace outside both source trees.

```sh
unset GOWORK
go work init ./vilox/engine ./vilox-device
module=github.com/vilox-io/vilox-device
version="$(GOWORK=off go -C vilox/engine list -m -f '{{.Version}}' "$module")"
go work edit -replace="$module@$version=./vilox-device"
cd vilox
python3 contracts/generate.py --check
go -C engine build ./...
```

Run the Device build from its checkout following its README. Set `VILOX_DEVICE_RUNTIME` to the absolute path of the resulting runtime directory when invoking `packaging/plugin.py build`. The packager checks the runtime version, generated schema, executor sources, scrcpy and mobile inventory. With a local module and no supplied Runtime, the Device builder uses `.toolchains/gradle-8.13/bin/gradle` and `third_party/scrcpy/build/scrcpy-server` in the product checkout.

## Upgrade a release

1. Build and verify one Device release. Publish its matching Go tag and both signed archives from the same source. Keep previous signed releases available for pinned builds.
2. In engine/, use `GOWORK=off go get github.com/vilox-io/vilox-device@vX.Y.Z` and `GOWORK=off go mod tidy`. Check the resolved version and commit go.mod and go.sum.
3. From the Vilox root regenerate contracts, review API differences, and run `python3 contracts/generate.py --check`. Check the Engine, Worker and Studio builds and the affected integration suites in CI.
4. Export `GOWORK=off`, unset `VILOX_DEVICE_RUNTIME` and pass `--release` to `packaging/plugin.py build`. Release builds and signing reject Device workspace modules and replacements. Keep the root SDK replacement `github.com/vilox-io/vilox => ..`. The packager downloads the exact signed Runtime from the selected tag. To reuse a signed release, set `VILOX_DEVICE_ASSETS` to its assets directory or pre-stage the Runtime archive, SHA256SUMS and SHA256SUMS.sig in `.toolchains/downloads/vilox-device/vX.Y.Z/`. Each invocation checks the signature, archive digest and source identities from a single source. An incomplete cache fails the build. Run `GOWORK=off python3 packaging/device_runtime.py --verify-release` to check the artifact separately.
5. Use a Device Runtime with `native/compliance/sbom.json`, `licenses/` and `provenance/` (Device 0.1.3 onward). CI and the plugin consume the Android release graph and Harmony declarations from that Runtime. The signing step compares the bundled executables' Go dependencies and native files against the pinned module and signed release. Check the resulting plugin, then install and prepare the devices on the acceptance host. Record Android, iOS and HarmonyOS Lab runs and the affected plugin cases.

Installing a newer standalone MCP moves its executable link. Vilox adopts the tested module and artifacts on its own release schedule. Both use a common device lock and the same user signing identities. An older host may require an upgrade if a newer executor is already installed. Finish the active session and release it before switching hosts.

## iOS USB preview

Device owns both the iOS capture provider and its isolated helper under
`cmd/vilox-ios-preview`. Build both from the same Device revision. The
packager includes the helper on macOS when the selected module supplies it,
embeds its camera permission description, and verifies its module identity
during release signing. Engine uses the provider's video capability to select
H.264. Device 0.1.5 and simulators use the screenshot stream. To exercise
unreleased Device changes locally use the Go workspace described above.
