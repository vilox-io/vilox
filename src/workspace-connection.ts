import {assertServiceRuntime} from './runtime-identity.js';
import {startServer} from './server.js';
import {Store} from './store.js';

export interface WorkspaceConnection {
  mode: 'attached' | 'owned';
  url: string;
  launchUrl: string;
  call<T = unknown>(method: string, input?: unknown): Promise<T>;
  close(): Promise<void>;
}

export async function connectWorkspace(root: string): Promise<WorkspaceConnection> {
  const probe = new Store(root);
  await probe.init();
  let endpoint: {url: string; token: string} | undefined;
  try { endpoint = await probe.get('runtime', 'service'); }
  catch (error: any) { if (error.code !== 'ENOENT') throw error; }
  finally { probe.close(); }

  if (endpoint) {
    if (!/^http:\/\/127\.0\.0\.1:\d+$/.test(endpoint.url) || !/^[a-f0-9]{64}$/.test(endpoint.token)) throw new Error('Workspace service record is invalid');
    let response: Response | undefined;
    try {
      response = await fetch(`${endpoint.url}/api/call`, {
        method: 'POST',
        headers: {Authorization: `Bearer ${endpoint.token}`, 'Content-Type': 'application/json'},
        body: JSON.stringify({method: 'service.info', input: {}}),
        signal: AbortSignal.timeout(3000),
      });
    } catch {/* A stale endpoint is reconciled by the service lease below. */}
    if (response) {
      const info: any = await response.json();
      if (!response.ok) throw new Error(`Owning Vela service refused attachment (${response.status})`);
      await assertServiceRuntime(info);
      const call = async <T>(method: string, input: unknown = {}): Promise<T> => {
        const result = await fetch(`${endpoint!.url}/api/call`, {
          method: 'POST',
          headers: {Authorization: `Bearer ${endpoint!.token}`, 'Content-Type': 'application/json'},
          body: JSON.stringify({method, input}),
          signal: AbortSignal.timeout(86_700_000),
        });
        const value: any = await result.json();
        if (!result.ok) throw Object.assign(new Error(value.error ?? `Vela service error ${result.status}`),{code:value.code,details:value.details});
        return value as T;
      };
      return {mode: 'attached', url: endpoint.url, launchUrl: `${endpoint.url}/#token=${endpoint.token}`, call, close: async () => {}};
    }
  }

  const owned = await startServer(root);
  return {mode: 'owned', url: owned.url, launchUrl: owned.launchUrl, call: (method, input = {}) => owned.service.call(method, input), close: () => owned.close()};
}
