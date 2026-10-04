# Vela Harmony Demo

Owned, offline ArkUI fixture for Vela's Harmony Driver. `vela-input` updates
`vela-echo`; `vela-submit` copies the value to `vela-submitted`. It uses no
account, network, permissions, or Bilibili data.

Unsigned simulator build:

```sh
npm run build:demo:harmony
```

A physical device requires a valid local Harmony debug signing configuration.
Vela copies that configuration only into ignored `outputs/` and never stores its
passwords or certificates in this repository:

```sh
node scripts/build-harmony-demo.mjs \
  --signing-project /absolute/path/to/local-signed-project \
  --bundle-id PROFILE_BOUND_BUNDLE \
  --device HDC_SERIAL --install
```

Use DevEco Studio's HDC at
`/Applications/DevEco-Studio.app/Contents/sdk/default/openharmony/toolchains/hdc`.
Demo success proves the Provider contract only, not Bilibili business behavior.
