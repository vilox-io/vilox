import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp, rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {startServer} from '../server.js';
import {connectWorkspace} from '../workspace-connection.js';
import {Store} from '../store.js';

await test('CLI and MCP connections attach to one owning workspace service', async () => {
  const root = await mkdtemp(path.join(os.tmpdir(), 'vela-connection-'));
  let owner: Awaited<ReturnType<typeof startServer>> | undefined;
  let replacement: Awaited<ReturnType<typeof connectWorkspace>> | undefined;
  try {
    owner = await startServer(root);
    const attached = await connectWorkspace(root);
    assert.equal(attached.mode, 'attached');
    const info: any = await attached.call('service.info');
    assert.equal(info.product.apiVersion, 1);
    const nativeCall=owner.service.call.bind(owner.service);let delayed=0,disconnected=0;
    owner.service.call=async<T>(method:string,input?:unknown):Promise<T>=>{
      if(method==='connection.delayed'){delayed++;await new Promise(resolve=>setTimeout(resolve,25));return{complete:true} as T;}
      if(method==='connection.disconnected'){disconnected++;owner!.server.closeAllConnections();return{complete:true} as T;}
      if(method==='connection.rejected')throw Object.assign(new Error('Rejected before dispatch'),{code:'ACTION_REJECTED',diagnostic:{dispatched:false}});
      return nativeCall<T>(method,input);
    };
    assert.deepEqual(await attached.call('connection.delayed'),{complete:true});assert.equal(delayed,1);
    await assert.rejects(attached.call('connection.rejected'),(error:any)=>error.code==='ACTION_REJECTED'&&error.details?.dispatched===false);
    await assert.rejects(attached.call('connection.disconnected'));assert.equal(disconnected,1,'Unknown transport outcomes must not replay the operation');
    assert.equal((await attached.call<any>('service.info')).product.apiVersion,1);
    await attached.close();
    assert.equal((await owner.service.call('service.info') as any).product.name, 'Vela');
    await owner.close(); owner = undefined;
    const probe = new Store(root); await probe.init();
    await assert.rejects(probe.get('runtime', 'service'), /Missing runtime\/service/);
    probe.close();
    replacement = await connectWorkspace(root);
    assert.equal(replacement.mode, 'owned');
  } finally {
    await replacement?.close().catch(() => {});
    await owner?.close().catch(() => {});
    await rm(root, {recursive: true, force: true});
  }
});
