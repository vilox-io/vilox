import { UiTestBackend } from './UiTestBackend';
import systemDateTime from '@ohos.systemDateTime';

export interface ForegroundTime {
  now(): number;
  wait(durationMs: number): Promise<void>;
}

class SystemForegroundTime implements ForegroundTime {
  now(): number { return systemDateTime.getUptime(systemDateTime.TimeType.STARTUP, false); }
  async wait(durationMs: number): Promise<void> {
    await new Promise<void>((resolve: () => void) => setTimeout(resolve, durationMs));
  }
}

// Only call after aa's process completion is confirmed. This loop never
// dispatches input: a window can be absent/replaced while an ability starts.
// The uptime budget gates each read and pause. An admitted synchronous UiTest
// read can outlive it; await that read before cleanup or another native call.
export async function awaitAbilityForeground(driver: UiTestBackend, app: string, epoch: string,
  currentEpoch: () => string, time: ForegroundTime = new SystemForegroundTime()): Promise<string> {
  const success = 'aa_start_completed_target_foreground';
  const changed = 'aa_start_completed_epoch_changed';
  const failed = 'aa_start_completed_foreground_read_failed';
  let basis = 'aa_start_completed_target_not_foreground';
  let previous = time.now();
  if (!Number.isFinite(previous) || previous < 0) { return failed; }
  const deadline = previous + 5000;
  const remaining = (): number => {
    const now = time.now();
    if (!Number.isFinite(now) || now < previous) { throw new Error('foreground clock unavailable'); }
    previous = now;
    return Math.max(0, deadline - now);
  };
  while (true) {
    try {
      if (currentEpoch() !== epoch) { return changed; }
      if (remaining() === 0) { return basis; }
      const window = await driver.findWindow({ bundleName: app, focused: true });
      if (currentEpoch() !== epoch) { return changed; }
      if (remaining() === 0) { return basis; }
      basis = 'aa_start_completed_target_not_foreground';
      if (window) {
        const actual = await window.getBundleName();
        if (currentEpoch() !== epoch) { return changed; }
        if (remaining() === 0) { return basis; }
        const focused = await window.isFocused();
        if (currentEpoch() !== epoch) { return changed; }
        const budget = remaining();
        if (budget === 0) { return basis; }
        if (actual === app && focused) {
          const idle = await driver.waitForIdle(400, budget);
          if (currentEpoch() !== epoch) { return changed; }
          if (remaining() === 0) { return basis; }
          if (idle) {
            // The same native window object must still belong to the target
            // and hold focus after idle. A lost window is a retryable read,
            // never permission to accept another window or re-launch aa.
            const finalApp = await window.getBundleName();
            if (currentEpoch() !== epoch) { return changed; }
            if (remaining() === 0) { return basis; }
            const finalFocus = await window.isFocused();
            if (currentEpoch() !== epoch) { return changed; }
            if (remaining() === 0) { return basis; }
            if (finalApp === app && finalFocus) { return success; }
          }
        }
      }
    } catch (error) { basis = failed; }
    try {
      if (currentEpoch() !== epoch) { return changed; }
      const budget = remaining();
      if (budget === 0) { return basis; }
      await time.wait(Math.min(50, budget));
    } catch (error) { return failed; }
  }
}
