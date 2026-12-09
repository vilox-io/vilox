import { randomUUID } from 'node:crypto';
import { type TestContext } from '@vilox/test';

// Shared Lab helpers. No sleeps anywhere: every wait is on UI or backend state.

export const HOST_ORIGIN = 'http://127.0.0.1:8787';

interface LabPreparation {
  instance: string;
  deviceOrigin: string;
  untrustedTlsOrigin: string;
}

export const labPreparation = (context: TestContext) =>
  context.backend.get<LabPreparation>('/qa/preparation', { origin: HOST_ORIGIN });

export const id = (context: TestContext, value: string) => context.ui.locator({ id: value });

export const deviceBackendURL = async (context: TestContext, path: string) =>
  new URL(path, (await labPreparation(context)).deviceOrigin).href;

export const backendOrigin = (context: TestContext) => HOST_ORIGIN;

export async function launchArguments(context: TestContext, run: string, renderDelay = 'off') {
  const prep = await labPreparation(context);
  const proxy = await context.net.proxy();
  return { labServer: prep.deviceOrigin, labServerInstance: prep.instance,
    labRenderDelay: renderDelay, labRun: run, labStartup: 'off', labProxy: proxy.proxyAddress };
}

export async function open(context: TestContext, screen: string, options: { renderDelay?: string } = {}): Promise<string> {
  const run = randomUUID();
  const args = await launchArguments(context, run, options.renderDelay ?? 'random');
  await context.app.terminate();
  await context.app.launch({ arguments: args });
  if (screen !== 'home') {
    const nav = id(context, 'lab-nav-' + screen);
    await nav.scrollIntoViewIfNeeded({ direction: 'up' });
    await nav.click();
  }
  if (screen === 'shop') {
    await id(context, 'lab-shop-ready').waitFor({ timeoutMs: context.timeouts.remainingMs() });
  }
  return run;
}

export interface LabState {
  counts: Record<string, number>;
  requests: Array<{ path: string; proto: string }>;
  logins: number;
  orders: Array<{ id: string; totalCents: number }>;
  wsMessages: number;
  sseStreams: number;
  grpcCalls: number;
}

/** GET /qa/state filtered by X-Lab-Run. */
export const backendState = (context: TestContext, run: string) => {
  return context.backend.get<LabState>('/qa/state?run=' + encodeURIComponent(run), { origin: HOST_ORIGIN });
};
