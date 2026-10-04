# @vela/device

Internal Vela package containing the single Driver contract and one implementation
per platform:

- Android: adb plus Vela Helper for the fast semantic tree.
- iOS: XCTest through the vendored, locally built WDA.
- HarmonyOS: HDC plus the platform UiTest command.

The public surface is intentionally small:

```ts
import {devices, driverFor, DeviceLock} from '@vela/device';
import type {Driver} from '@vela/device';
```

A Driver can identify and launch an App, observe UI, dispatch a guarded action,
collect bounded logs/evidence, and close owned resources. Business fixtures,
verdicts, and reports remain in the Vela application layer.

`Action` values bind semantic operations to a current `observationId`. Drivers
re-observe before dispatch and reject stale, ambiguous, hidden, disabled, or
foreign targets. A transport failure is an unknown outcome and must not be
replayed automatically.

Build:

```sh
npm run build -w @vela/device
```

Local native assets use `VELA_DEVICE_ASSETS`. Device-specific physical iOS WDA
products use `VELA_IOS_WDA_ROOT`; they are signed locally and are not distributed
inside the generic Mac package.
