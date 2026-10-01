# Persisted Android proxy recovery

New proxy leases record the owner PID and host alongside their exact original
setting and allocated ADB reverse mapping. `proxy.recover` is an explicit
workbench service operation available through `vela call proxy.recover --file
request.json` (use the original workspace with `--home`). The desktop or
`vela ui --home PATH --no-open` service must already be running for that workspace;
`vela call` does not start a service. The request contains
`leaseId` and the exact Android `device` object from device discovery.

Recovery takes the machine-wide device lock, validates the persisted record,
and requires the recorded owner to be confirmed dead on this host. A live or
unverifiable PID, wrong device/host, malformed route, active device lock or
reserved workbench device prevents recovery. PID reuse conservatively refuses
recovery. Records without owner identity are not automatically upgraded.

The original proxy setting is restored only while the current setting still
matches the installed route (or is already the original). A changed setting is
preserved and reported as conflict. Only the matching owned reverse mapping is
removed, with removal readback. A repeated completed recovery is idempotent.
Tests are never replayed as part of recovery.

Validation: `scripts/test-proxy-recovery.mjs emulator-N` positively checks an
Android simulator, creates an isolated workspace and loopback listener, starts
a child that acquires a device lock and proxy then exits without cleanup, and
starts the actual workbench server and invokes `vela call proxy.recover`, then
verifies exact original proxy and reverse mappings after persisted recovery.
The service is closed before the acceptance report is finalized.
It does not navigate an app or operate physical devices.

The device sidebar now lists unresolved leases and offers explicit recovery.
The service rechecks ownership and device locks when the button is used.

Limits: automatic startup reconciliation is not yet wired. A crash between ADB port allocation and lease persistence can still
leave an unrecorded tunnel; this API cannot infer ownership for that tunnel.
A copied workspace is not proof of device ownership. Full crash recovery across
all resources and entrypoints remains incomplete.

Packaged desktop acceptance uses the same simulator fixture, but clicks the
actual device-sidebar button instead of invoking the CLI:

```sh
VELA_PACKAGED_EXECUTABLE=release/desktop/mac-arm64/Vela.app/Contents/MacOS/Vela \
  node scripts/test-proxy-recovery.mjs emulator-5560
```

It asserts packaged `app.asar` identity, records before/after screenshots,
checks persisted restoration and actual device state, and closes the desktop.
The serial must identify your confirmed simulator.
