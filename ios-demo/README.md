# Vilox iOS Demo

Owned, offline SwiftUI fixture for Vilox's physical-device Driver contract. It
contains stable accessibility identifiers for text input, submit/readback,
click state, scrolling, two independent nested 80-row lazy lists, and a native
confirmation dialog. It uses no account, network, permissions, or
Bilibili data.

Build with a development team and a bundle ID covered by a local provisioning
profile; add `--install` to install on the selected device:

```sh
node scripts/build-ios-demo.mjs \
  --device DEVICE_UDID --team TEAM_ID --bundle-id dev.vilox.demo --install
```

The script uses only local Xcode profiles unless `--provision` is explicitly
supplied. Signing identities and profiles remain outside the repository. Demo
success proves only the Vilox iOS Provider contract.
