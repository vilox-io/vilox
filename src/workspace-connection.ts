import {assertServiceRuntime} from './runtime-identity.js';
import {startServer} from './server.js';
import {Store} from './store.js';
import {request as httpRequest} from 'node:http';
import {connectRemoteWorkspace,type RemoteWorkspaceOptions} from './remote-workspace.js';

export interface WorkspaceConnection {
  mode: 'attached' | 'owned' | 'remote';
  url: string;
  launchUrl: string;
  call<T = unknown>(method: string, input?: unknown): Promise<T>;
  artifact?(relative:string,expected:{size:number;sha256:string}):Promise<Buffer>;
  close(): Promise<void>;
}

export async function connectWorkspace(root: string, remote?:RemoteWorkspaceOptions): Promise<WorkspaceConnection> {
  if(remote)return connectRemoteWorkspace(remote);
  const probe = new Store(root);
  await probe.init();
  let endpoint: {url: string; token: string} | undefined;
  try { endpoint = await probe.get('runtime', 'service'); }
  catch (error: any) { if (error.code !== 'ENOENT') throw error; }
  finally { probe.close(); }

  if (endpoint) {
    if (!/^http:\/\/127\.0\.0\.1:\d+$/.test(endpoint.url) || typeof endpoint.token!=='string'||endpoint.token.length<32||endpoint.token.length>512||! /^[\x21-\x7e]+$/.test(endpoint.token)) throw new Error('Workspace service record is invalid; select a public DeviceHost explicitly with --host');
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
        // fetch's independent five-minute response-header timeout can interrupt
        // a still-running suite. Keep one request under the explicit transport
        // ceiling; execution deadlines and cancellation belong to the Service.
        return new Promise<T>((resolve,reject)=>{
          const body=JSON.stringify({method,input});
          const request=httpRequest(`${endpoint!.url}/api/call`,{
            method:'POST',
            headers:{Authorization:`Bearer ${endpoint!.token}`,'Content-Type':'application/json','Content-Length':Buffer.byteLength(body),'X-Vela-Runtime':info.buildId},
            signal:AbortSignal.timeout(86_700_000),
          },async response=>{
            try{
              const chunks:Buffer[]=[];for await(const chunk of response)chunks.push(Buffer.from(chunk));
              const value:any=JSON.parse(Buffer.concat(chunks).toString('utf8')),status=response.statusCode??0;
              if(status<200||status>=300)throw Object.assign(new Error(value.error??`Vela service error ${status}`),{code:value.code,details:value.details});
              resolve(value as T);
            }catch(error){reject(error);}
          });
          request.once('error',reject);request.end(body);
        });
      };
      return {mode: 'attached', url: endpoint.url, launchUrl: `${endpoint.url}/#token=${endpoint.token}`, call, close: async () => {}};
    }
  }

  const owned = await startServer(root);
  return {mode: 'owned', url: owned.url, launchUrl: owned.launchUrl, call: (method, input = {}) => owned.service.call(method, input), close: () => owned.close()};
}
