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
test('split device and Wright implementations participate in the service identity',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-build-layers-'));
 const dist=path.join(root,'app'),device=path.join(root,'device'),wright=path.join(root,'wright');
 for(const dir of [dist,device,wright])await mkdir(dir);
 await writeFile(path.join(dist,'server.js'),'app');await writeFile(path.join(device,'sdk.js'),'device1');await writeFile(path.join(wright,'execute.js'),'wright1');
 const packages={device,wright},original=await runtimeIdentity(dist,{},packages);
 await writeFile(path.join(device,'sdk.js'),'device2');assert.notEqual(await runtimeIdentity(dist,{},packages),original);
 await writeFile(path.join(device,'sdk.js'),'device1');await writeFile(path.join(wright,'execute.js'),'wright2');assert.notEqual(await runtimeIdentity(dist,{},packages),original);
});

test('product dependency guard participates in the service identity',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-build-oops-')),dist=path.join(root,'dist'),cli=path.join(root,'cli');
 await mkdir(dist);await mkdir(cli);await writeFile(path.join(dist,'server.js'),'server');await writeFile(path.join(cli,'oops.mjs'),'guard1');
 const original=await runtimeIdentity(dist,{}, {cli});await writeFile(path.join(cli,'oops.mjs'),'guard2');assert.notEqual(await runtimeIdentity(dist,{}, {cli}),original);
});
