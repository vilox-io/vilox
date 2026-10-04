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
