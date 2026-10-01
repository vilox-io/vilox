import test from 'node:test';import assert from 'node:assert/strict';import path from 'node:path';import {pathToFileURL} from 'node:url';
const base=path.resolve(process.env.VELA_FILES_VALIDATION??path.join(import.meta.dirname,'../packages/device/dist'));
const {AppFileProcessOwner,AppFileOwnershipError}=await import(pathToFileURL(path.join(base,'app-files.js')).href);
test('signal EPERM returns an owned capture error instead of escaping a timeout callback',async()=>{
 const owner=new AppFileProcessOwner(),original=process.kill;let failed=0;
 process.kill=(pid,signal)=>{if(pid<0&&signal==='SIGTERM'){failed++;throw Object.assign(Error('fixture EPERM'),{code:'EPERM'});}return original(pid,signal);};
 try{await assert.rejects(owner.capture(process.execPath,['-e','setTimeout(()=>{},80)'],30,1024),AppFileOwnershipError);assert.equal(failed,1);owner.assertClosed();}finally{process.kill=original;owner.assertClosed();}
});
test('EPERM on the liveness probe retains ownership until a later real probe confirms absence',async()=>{
 const owner=new AppFileProcessOwner(),original=process.kill;let group;
 process.kill=(pid,signal)=>{if(pid<0&&signal==='SIGTERM'){group=pid;throw Object.assign(Error('fixture signal denial'),{code:'EPERM'});}if(pid===group&&signal===0)throw Object.assign(Error('fixture probe denial'),{code:'EPERM'});return original(pid,signal);};
 try{await assert.rejects(owner.capture(process.execPath,['-e','setTimeout(()=>{},80)'],30,1024),AppFileOwnershipError);assert.ok(group<0);assert.throws(()=>owner.assertClosed(),AppFileOwnershipError);}finally{process.kill=original;owner.assertClosed();}
});
