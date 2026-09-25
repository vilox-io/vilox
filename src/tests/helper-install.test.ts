import test from 'node:test';import assert from 'node:assert/strict';import {mkdtemp,writeFile} from 'node:fs/promises';import path from 'node:path';import os from 'node:os';
import {helperArtifact} from '../helper-install.js';import {bytesHash} from '../store.js';
test('helper installer rejects artifacts whose content no longer matches its manifest',async()=>{
 const dir=await mkdtemp(path.join(os.tmpdir(),'mtest-helper-file-'));const apk=path.join(dir,'mtest-helper.apk'),bytes=Buffer.from('test-only-apk');
 await writeFile(apk,bytes);await writeFile(path.join(dir,'mtest-helper.json'),JSON.stringify({package:'dev.mtest.helper',protocol:1,version:'test',sha256:bytesHash(bytes)}));
 const previous=process.env.MTEST_HELPER_APK;process.env.MTEST_HELPER_APK=apk;
 try{assert.equal((await helperArtifact()).sha256,bytesHash(bytes));await writeFile(apk,'changed');await assert.rejects(helperArtifact(),/校验失败/);}finally{if(previous===undefined)delete process.env.MTEST_HELPER_APK;else process.env.MTEST_HELPER_APK=previous;}
});

test('helper update cannot interleave with a test that owns the device',async()=>{
 const {Store}=await import('../store.js');const {DeviceLock}=await import('../devices.js');const {installHelper}=await import('../helper-install.js');
 const root=await mkdtemp(path.join(os.tmpdir(),'mtest-helper-lease-')),store=new Store(root);await store.init();
 const apk=path.join(root,'mtest-helper.apk'),bytes=Buffer.from('fixture');await writeFile(apk,bytes);await writeFile(path.join(root,'mtest-helper.json'),JSON.stringify({package:'dev.mtest.helper',protocol:1,sha256:bytesHash(bytes)}));
 const prior=process.env.MTEST_HELPER_APK;process.env.MTEST_HELPER_APK=apk;const owner=new DeviceLock();await owner.acquire(store,'fake');
 try{await assert.rejects(installHelper({id:'fake',name:'fake',platform:'android',kind:'physical',status:'device'},store),/owned by another/);}finally{await owner.release();if(prior===undefined)delete process.env.MTEST_HELPER_APK;else process.env.MTEST_HELPER_APK=prior;}
});
