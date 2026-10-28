import { UiTestBackend } from './UiTestBackend';
import systemDateTime from '@ohos.systemDateTime';
import { nativeSDKCode } from './NativeReadError';

export interface FocusTime {
  now(): number;
  wait(durationMs: number): Promise<void>;
}

class SystemFocusTime implements FocusTime {
  now(): number { return systemDateTime.getUptime(systemDateTime.TimeType.STARTUP, false); }
  async wait(durationMs: number): Promise<void> {
    await new Promise<void>((resolve: () => void) => setTimeout(resolve, durationMs));
  }
}

export interface AbilityFocus {
  status: 'confirmed' | 'unchanged' | 'read_failed' | 'stopped';
  bundleName?: string;
}

// Call only after the lifecycle input has completed. Event-idle does not
// establish a focus transition: it can describe the UI before that input.
// Read the actual window condition, never replay Home or aa start. An admitted
// SDK read can outlive the budget and must still drain before any next call.
async function awaitAbilityFocus(driver: UiTestBackend, app: string, foreground: boolean, timeoutMs: number,
  current: () => void, time: FocusTime): Promise<AbilityFocus> {
  let result: AbilityFocus = { status: 'unchanged' };
  let failure: Object | undefined;
  const finish = (): AbilityFocus => {
    if (result.status === 'read_failed' && failure !== undefined) {
      console.error('VILOX_FOCUS_READ_FAILURE ' + JSON.stringify({ error: String(failure), sdkCode: nativeSDKCode(failure) }));
    }
    return result;
  };
  let previous = time.now();
  if (!Number.isFinite(previous) || previous < 0) { return { status: 'read_failed' }; }
  const deadline = previous + timeoutMs;
  const remaining = (): number => {
    const now = time.now();
    if (!Number.isFinite(now) || now < previous) { throw new Error('foreground clock unavailable'); }
    previous = now;
    return Math.max(0, deadline - now);
  };
  while (true) {
    try {
      current();
      if (remaining() === 0) { return finish(); }
      const window = await driver.findWindow(foreground ? { bundleName: app, focused: true } : { focused: true });
      current();
      if (remaining() === 0) { return finish(); }
      result = { status: 'unchanged' };
      failure = undefined;
      if (window) {
        // The compound foreground query already checks both fields. Only
        // background needs the new owner's name for the later context guard.
        const bundleName = foreground ? app : await window.getBundleName();
        current();
        if (remaining() === 0) { return result; }
        if (!bundleName) { throw new Error('focused window has no application identity'); }
        if (foreground || bundleName !== app) {
          const focused = foreground || await window.isFocused();
          current();
          if (remaining() === 0) { return result; }
          if (focused) { return { status: 'confirmed', bundleName: bundleName }; }
        }
      }
    } catch (error) {
      try { current(); } catch (stopped) { return { status: 'stopped' }; }
      failure = error;
      result = { status: 'read_failed' };
    }
    try {
      current();
      const budget = remaining();
      if (budget === 0) { return finish(); }
      await time.wait(Math.min(50, budget));
    } catch (error) {
      try { current(); } catch (stopped) { return { status: 'stopped' }; }
      return { status: 'read_failed' };
    }
  }
}

export async function awaitAbilityForeground(driver: UiTestBackend, app: string, current: () => void,
  time: FocusTime = new SystemFocusTime()): Promise<string> {
  const result = await awaitAbilityFocus(driver, app, true, 5000, current, time);
  switch (result.status) {
    case 'confirmed': return 'aa_start_completed_target_foreground';
    case 'stopped': return 'aa_start_completed_session_stopping';
    case 'read_failed': return 'aa_start_completed_foreground_read_failed';
    default: return 'aa_start_completed_target_not_foreground';
  }
}

export async function awaitAbilityBackground(driver: UiTestBackend, app: string, current: () => void,
  time: FocusTime = new SystemFocusTime()): Promise<AbilityFocus> {
  return awaitAbilityFocus(driver, app, false, 3000, current, time);
}
