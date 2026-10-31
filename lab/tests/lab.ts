import { randomUUID } from 'node:crypto';
import type { TestContext } from '@vilox/test';

// Shared Lab helpers. No sleeps anywhere: every wait is on UI or backend state.

export const id = (context: TestContext, value: string) => context.ui.locator({ id: value });

/**
 * Cold-starts Lab with the random render delay on (spec labRenderDelay) and a
 * fresh run id so backend state can be filtered to this attempt.
 */
export async function open(context: TestContext, screen: string, options: { renderDelay?: string } = {}): Promise<string> {
  const run = randomUUID();
  await context.app.terminate();
  await context.app.launch({ arguments: { labRenderDelay: options.renderDelay ?? 'random', labRun: run } });
  if (screen !== 'home') {
    const nav = id(context, 'lab-nav-' + screen);
    await nav.scrollIntoViewIfNeeded({ direction: 'up' });
    await nav.click();
  }
  return run;
}

export interface LabState {
  counts: Record<string, number>;
  logins: number;
  orders: Array<{ id: string; totalCents: number }>;
  wsMessages: number;
  sseStreams: number;
  grpcCalls: number;
}

/** GET /qa/state filtered by X-Lab-Run. */
export const backendState = (context: TestContext, run: string) =>
  context.backend.get<LabState>('/qa/state?run=' + encodeURIComponent(run));

export const recovery = { max: 1, baseline: 'beforeEach' as const };
