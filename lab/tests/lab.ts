import { createHash, randomUUID, X509Certificate } from 'node:crypto';
import { runtime, type TestContext } from '@vilox/test';

// Shared Lab helpers. No sleeps anywhere: every wait is on UI or backend state.

export const id = (context: TestContext, value: string) => context.ui.locator({ id: value });

export interface LabPreparation {
  hostOrigin: string;
  serverInstance: string;
  devices: Record<string, { routeId: string; deviceOrigin: string; hostOrigin: string;
    transport: 'h2c' | 'tls'; kind: 'reverse' | 'direct'; proofRef: string }>;
}

export interface LabTLSFixture {
  version: 'vilox-lab-fixture-tls-2';
  instance: string;
  caDerBase64: string;
  caSha256: string;
  leafSha256: string;
  notAfter: string;
  receiptSha256: string;
  devices: Record<string, { origin: string; controlOrigin: string; routeId: string; routeProofRef: string }>;
}

function fixtureArgument(context: TestContext, preparation: LabPreparation): string | undefined {
  const config = runtime().projectConfig;
  const platform = runtime().platform;
  const route = preparation.devices[context.deviceId];
  const owned = platform === 'harmony' || platform === 'ios' && route.kind === 'reverse';
  if (platform === 'android' || owned && route.transport !== 'tls') return;
  const fixture = config?.tlsFixture as LabTLSFixture | undefined;
  if (fixture === undefined && owned) throw new Error('LAB_FIXTURE_TLS_MATERIAL_REQUIRED');
  if (fixture === undefined) return;
  const selected = fixture.devices?.[context.deviceId];
  const workspace = config?.workspaceSnapshot as { backendOrigins?: string[] } | undefined;
  if (fixture.version !== 'vilox-lab-fixture-tls-2' || fixture.instance !== preparation.serverInstance ||
      !selected || selected.controlOrigin !== route.hostOrigin || !selected.routeId ||
      !selected.routeProofRef || (owned &&
        (selected.routeId !== route.routeId || selected.routeProofRef !== route.proofRef)))
    throw new Error('LAB_FIXTURE_TLS_IDENTITY_MISMATCH');
  const endpoint = origin(selected.origin);
  const exactOrigin = owned
    ? endpoint === route.deviceOrigin && workspace?.backendOrigins?.includes(route.hostOrigin)
    : workspace?.backendOrigins?.includes(endpoint) && new URL(endpoint).hostname === new URL(selected.controlOrigin).hostname;
  if (!endpoint.startsWith('https://') || !exactOrigin)
    throw new Error('LAB_FIXTURE_TLS_ORIGIN_MISMATCH');
  if (typeof fixture.caDerBase64 !== 'string' || typeof fixture.caSha256 !== 'string')
    throw new Error('LAB_FIXTURE_TLS_CA_INVALID');
  const der = Buffer.from(fixture.caDerBase64, 'base64');
  if (!der.length || der.toString('base64') !== fixture.caDerBase64 ||
      createHash('sha256').update(der).digest('hex') !== fixture.caSha256)
    throw new Error('LAB_FIXTURE_TLS_CA_INVALID');
  const ca = new X509Certificate(der);
  if (!ca.ca || !ca.raw.equals(der) || Date.now() < Date.parse(ca.validFrom) || Date.now() >= Date.parse(ca.validTo))
    throw new Error('LAB_FIXTURE_TLS_CA_INVALID');
  return JSON.stringify({ origin: endpoint, instance: fixture.instance,
    caDerBase64: fixture.caDerBase64, caSha256: fixture.caSha256 });
}

function origin(value: unknown): string {
  if (typeof value !== 'string') throw new Error('LAB_PREPARATION_REQUIRED');
  const parsed = new URL(value);
  if (!['http:', 'https:'].includes(parsed.protocol) || parsed.origin !== value ||
      parsed.username || parsed.password) throw new Error('LAB_PREPARATION_ORIGIN_INVALID');
  return value;
}

/** Routes are actual Engine receipts frozen while prepare.py owns the consumer. */
function selectedPreparation(context: TestContext) {
  const config = runtime().projectConfig;
  const preparation = config?.labPreparation as LabPreparation | undefined;
  const workspace = config?.workspaceSnapshot as { backendOrigins?: string[] } | undefined;
  if (!preparation || !preparation.serverInstance) throw new Error('LAB_PREPARATION_REQUIRED');
  const host = origin(preparation.hostOrigin);
  if (!workspace?.backendOrigins?.includes(host))
    throw new Error('LAB_PREPARATION_BACKEND_ORIGIN_MISMATCH');
  const device = preparation.devices?.[context.deviceId];
  if (!device) throw new Error('LAB_PREPARATION_DEVICE_ROUTE_MISSING');
  if (!device.routeId || !device.proofRef || !['reverse', 'direct'].includes(device.kind))
    throw new Error('LAB_PREPARATION_DEVICE_ROUTE_UNCONFIRMED');
  const routedHost = origin(device.hostOrigin);
  if (!workspace.backendOrigins.includes(routedHost))
    throw new Error('LAB_PREPARATION_BACKEND_ORIGIN_MISMATCH');
  const endpoint = origin(device.deviceOrigin);
  if ((device.transport === 'tls' && !endpoint.startsWith('https://')) ||
      (device.transport === 'h2c' && !endpoint.startsWith('http://')) ||
      !['h2c', 'tls'].includes(device.transport)) throw new Error('LAB_PREPARATION_TRANSPORT_MISMATCH');
  return { preparation, host, endpoint };
}

/** A WebView's server address is the device route, which may differ from the host. */
export const deviceBackendURL = (context: TestContext, path: string) =>
  new URL(path, selectedPreparation(context).endpoint).href;

export const backendOrigin = (context: TestContext) => selectedPreparation(context).host;

/** Both addresses come from the frozen definition, never ambient environment. */
export async function launchArguments(context: TestContext, run: string, renderDelay = 'off') {
  const { preparation, host, endpoint } = selectedPreparation(context);
  const server = await context.backend.get<{ instance: string }>('/qa/preparation', { origin: host });
  if (server.instance !== preparation.serverInstance) throw new Error('LAB_PREPARATION_SERVER_REPLACED');
  const fixture = fixtureArgument(context, preparation);
  return { labServer: endpoint, labServerInstance: preparation.serverInstance,
    labRenderDelay: renderDelay, labRun: run, labStartup: 'off',
    ...(fixture === undefined ? {} : { labFixtureTLS: fixture }) };
}

/** Cold start with an explicitly prepared route and a distinct request identity. */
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
  const { host } = selectedPreparation(context);
  return context.backend.get<LabState>('/qa/state?run=' + encodeURIComponent(run), { origin: host });
};
