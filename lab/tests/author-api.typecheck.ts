import type { TestContext } from '@vilox/test';

// Compile-only contract checks against the built production SDK. Never executed.
declare const context: TestContext;
const ownedAttemptDevice: string = context.deviceId;
void ownedAttemptDevice;

// @ts-expect-error The attempt owns this identity; a case cannot replace it.
context.deviceId = 'another-device';

context.ui.observe({ projection: 'tree' });
context.ui.observe({ projection: 'pixels' });
context.ui.observe({ projection: 'combined' });
// @ts-expect-error Native observations have no "none" projection.
context.ui.observe({ projection: 'none' });
