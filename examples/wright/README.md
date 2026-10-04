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
