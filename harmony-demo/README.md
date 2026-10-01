# Vela Harmony input fixture

Owned, offline ArkUI fixture for Vela device acceptance. No account, network,
permissions, or production app data is used. `vela-input` emits `onChange` into
`vela-echo`; Submit copies that state into a separate `vela-submitted` label.
These readbacks verify application state as well as the input node text.

Build with DevEco Studio's bundled Hvigor and installed HarmonyOS 6.1.1 SDK:

```sh
cd harmony-demo
DEVECO_SDK_HOME=/Applications/DevEco-Studio.app/Contents/sdk \
  /Applications/DevEco-Studio.app/Contents/tools/hvigor/bin/hvigorw \
  --mode module -p product=default -p module=entry@default assembleHap --no-daemon
```

The unsigned output is `entry/build/default/outputs/default/entry-default-unsigned.hap`.
It is accepted by the tested Harmony emulator; this is not a signed physical-device
release. Install only after confirming the selected HDC target is a simulator.
From the repository root, with the fixture installed and TypeScript built:

```sh
node scripts/test-harmony-input.mjs HDC_SIMULATOR_ID
```

The harness refuses targets not classified as an online Harmony simulator,
uses an isolated Vela home, restarts only `dev.vela.demo`, checks Unicode input,
replacement, clearing and submitted state, and closes its session and daemon.
Receipts and externally measured CLI wall times are stored under
`../work/vela-enterprise-goal/harmony-input/run-TIMESTAMP`.
This covers a single text input and does not prove all ArkUI widgets, IMEs,
long-running stability or Bilibili business behavior.
