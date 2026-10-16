# Vilox Harmony Demo

Owned, offline ArkUI fixture for Vilox's Harmony Driver. It matches the Android
and iOS Demo: input and live echo, submit and readback, tap count, and a
12-row scrolling fixture, two independent 80-row lazy lists inside a scroll
container, and a native confirmation dialog. It uses no account, network, permissions, or
Bilibili data.

Unsigned simulator build:

```sh
npm run build:demo:harmony
```

A physical device requires a valid local Harmony debug signing configuration.
Vilox copies that configuration only into ignored `outputs/` and never stores its
passwords or certificates in this repository:

```sh
node scripts/build-harmony-demo.mjs \
  --signing-project /absolute/path/to/local-signed-project \
  --bundle-id dev.vilox.demo \
  --device HDC_SERIAL --install
```

Set `HDC_HOME` to DevEco Studio's `openharmony/toolchains` directory. Vilox uses
`$HDC_HOME/hdc`; add `HDC_HOME` to `PATH` when invoking `hdc` directly.
Demo success proves the Provider contract only, not Bilibili business behavior.
