import {assertServiceRuntime} from './runtime-identity.js';
import {ensureWorkspaceOwner,validateEndpoint,type LocalEndpoint} from './workspace-owner.js';
import {Store} from './store.js';
import {request as httpRequest} from 'node:http';
import {connectRemoteWorkspace,type RemoteWorkspaceOptions} from './remote-workspace.js';

export interface WorkspaceConnection {
  mode: 'attached' | 'remote';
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
  let attached = false;
  try {
      const initial=await ensureWorkspaceOwner(root,probe);
      let endpoint=initial.endpoint;
      const info=initial.info;
      let closed = false;
      const currentEndpoint = async () => {
        if (closed) throw new Error('Workspace connection is closed');
        const selected = await probe.get<LocalEndpoint>('runtime', 'service');
        validateEndpoint(selected);
        if (selected.url !== endpoint!.url || selected.token !== endpoint!.token) {
          const response = await fetch(`${selected.url}/api/call`, {
            method: 'POST',
            headers: {Authorization: `Bearer ${selected.token}`, 'Content-Type': 'application/json'},
            body: JSON.stringify({method: 'service.info', input: {}}),
            signal: AbortSignal.timeout(3000),
          });
          if (!response.ok) throw new Error(`Owning Vilox service refused attachment (${response.status})`);
          const replacement: any = await response.json();
          await assertServiceRuntime(replacement);
          if (replacement.buildId !== info.buildId) throw new Error('Workspace service runtime changed; reconnect before dispatching another operation');
          const latest = await probe.get<LocalEndpoint>('runtime', 'service');
          if (latest.url !== selected.url || latest.token !== selected.token) throw new Error('Workspace service changed during attachment; no operation was dispatched');
          endpoint = selected;
        }
        if (closed) throw new Error('Workspace connection is closed');
        return selected;
      };
      const call = async <T>(method: string, input: unknown = {}): Promise<T> => {
        // Resolve the current owner before this new request. A failed dispatched
        // request is never redirected or repeated after an owner replacement.
        const selected = await currentEndpoint();
        // fetch's independent five-minute response-header timeout can interrupt
        // a still-running suite. Keep one request under the explicit transport
        // ceiling; execution deadlines and cancellation belong to the Service.
        return new Promise<T>((resolve,reject)=>{
          const body=JSON.stringify({method,input});
          const request=httpRequest(`${selected.url}/api/call`,{
            method:'POST',
            headers:{Authorization:`Bearer ${selected.token}`,'Content-Type':'application/json','Content-Length':Buffer.byteLength(body),'X-Vilox-Runtime':info.buildId},
            signal:AbortSignal.timeout(86_700_000),
          },async response=>{
            try{
              const chunks:Buffer[]=[];for await(const chunk of response)chunks.push(Buffer.from(chunk));
              const value:any=JSON.parse(Buffer.concat(chunks).toString('utf8')),status=response.statusCode??0;
              if(status<200||status>=300)throw Object.assign(new Error(value.error??`Vilox service error ${status}`),{code:value.code,details:value.details});
              resolve(value as T);
            }catch(error){reject(error);}
          });
          request.once('error',reject);request.end(body);
        });
      };
      attached = true;
      return {mode: 'attached', get url() {return endpoint!.url;}, get launchUrl() {return `${endpoint!.url}/#token=${endpoint!.token}`;}, call, close: async () => {closed=true;probe.close();}};
  } finally {if (!attached) probe.close();}
}
