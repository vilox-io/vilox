import { randomUUID } from 'node:crypto';
import { runtime, type TestContext } from '@vilox/test';

// Shared Lab helpers. No sleeps anywhere: every wait is on UI or backend state.

export const HOST_ORIGIN = 'http://127.0.0.1:8787';
export const DEVICE_ORIGIN = 'https://lab.vilox.test:9443';

export const id = (context: TestContext, value: string) => context.ui.locator({ id: value });

export const deviceBackendURL = (context: TestContext, path: string) =>
  new URL(path, DEVICE_ORIGIN).href;

export const backendOrigin = (context: TestContext) => HOST_ORIGIN;

export async function launchArguments(context: TestContext, run: string, renderDelay = 'off') {
  const prep = await context.backend.get<{ instance: string; tlsFixture: { caDerBase64: string; caSha256: string } }>(
    '/qa/preparation', { origin: HOST_ORIGIN });
  const args: Record<string, string> = { labServer: DEVICE_ORIGIN, labServerInstance: prep.instance,
    labRenderDelay: renderDelay, labRun: run, labStartup: 'off' };
  const platform = runtime().platform;
  if (platform === 'ios' || platform === 'harmony') {
    args.labFixtureTLS = JSON.stringify({ origin: DEVICE_ORIGIN, instance: prep.instance,
      caDerBase64: prep.tlsFixture.caDerBase64, caSha256: prep.tlsFixture.caSha256 });
    args.labProxy = (await context.net.proxy()).proxyAddress;
  }
  return args;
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
