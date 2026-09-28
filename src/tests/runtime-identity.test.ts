import test from 'node:test';import assert from 'node:assert/strict';import {mkdtemp,mkdir,writeFile} from 'node:fs/promises';import path from 'node:path';import os from 'node:os';
import {runtimeIdentity} from '../runtime-identity.js';
test('unchanged frontend cannot conceal changed backend or device executables',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'mtest-build-'));await mkdir(path.join(root,'tests'));await writeFile(path.join(root,'server.js'),'v1');await writeFile(path.join(root,'helper.apk'),'helper1');
 const native={helper:path.join(root,'helper.apk')};const original=await runtimeIdentity(root,native);assert.equal(await runtimeIdentity(root,native),original);
 await writeFile(path.join(root,'tests','test.js'),'test only');assert.equal(await runtimeIdentity(root,native),original);
 await writeFile(path.join(root,'server.js'),'v2');assert.notEqual(await runtimeIdentity(root,native),original);
 await writeFile(path.join(root,'server.js'),'v1');await writeFile(path.join(root,'helper.apk'),'helper2');assert.notEqual(await runtimeIdentity(root,native),original);
 assert.notEqual(await runtimeIdentity(root,{helper:path.join(root,'missing.apk')}),original);
});
