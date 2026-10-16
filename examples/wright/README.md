# ViloxWright three-platform example

Build and install the same `dev.vilox.demo` contract on one ready Android, iOS,
and HarmonyOS device, then run:

```sh
vilox list --config examples/wright/vilox.config.ts
vilox test --config examples/wright/vilox.config.ts
```

The target projects have no `profileId`; they run directly through ViloxWright.
The example does not require a model. Reports are written under
`examples/wright/vilox-results` and keep each platform result separate.

Vilox defaults to activating the existing App, starting it only when necessary.
These Demo targets explicitly set `restartApp: true` because their counter,
list and drag assertions require fresh Demo state for each independent case.
Restarting does not clear stored App data. Business tests can omit this option
to preserve the current page, or establish their own state in fixtures.

The six shared cases cover input, submission, replacement/clearing, a counter,
scrolling, independent nested lists with repeated labels, and native dialogs.
Each nested list has 80 rows: Android uses recycled ListView cells, iOS uses
LazyVStack, and HarmonyOS uses List/LazyForEach. The test scrolls each list and
checks that the other list remains in place.

For the complete CLI/MCP, dialog guard, report integrity, cancellation and
device reuse checks, run `npm run test:device -- --target android=ID --target
ios=ID --target harmony=ID`. This requires three explicitly selected simulators
with the current Demo installed; it does not install or select another device.
