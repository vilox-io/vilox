# VelaWright three-platform example

Build and install the same `dev.vela.demo` contract on one ready Android, iOS,
and HarmonyOS device, then run:

```sh
vela list --config examples/wright/vela.config.ts
vela test --config examples/wright/vela.config.ts
```

The target projects have no `profileId`; they run directly through VelaWright.
The example does not require a model. Reports are written under
`examples/wright/vela-results` and keep each platform result separate.

The six shared cases cover input, submission, replacement/clearing, a counter,
scrolling, independent nested lists with repeated labels, and native dialogs.
Each nested list has 80 rows: Android uses recycled ListView cells, iOS uses
LazyVStack, and HarmonyOS uses List/LazyForEach. The test scrolls each list and
checks that the other list remains in place.

For the complete CLI/MCP, dialog guard, report integrity, cancellation and
device reuse checks, run `npm run test:device -- --target android=ID --target
ios=ID --target harmony=ID`. This requires three explicitly selected simulators
with the current Demo installed; it does not install or select another device.
