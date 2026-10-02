import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,mkdir,readFile,rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {startServer,ServerStartupError} from '../server.js';
import {Service} from '../service.js';
import http from 'node:http';

async function absent(root:string){await assert.rejects(readFile(path.join(root,'runtime/owner.json')),{code:'ENOENT'});}
async function fresh(){return mkdtemp(path.join(os.tmpdir(),'vela-stage2-startup-'));}
function networkDirectory(directory:string){const old=process.env.MTEST_NETWORK_BINARY;process.env.MTEST_NETWORK_BINARY=directory;return()=>{if(old===undefined)delete process.env.MTEST_NETWORK_BINARY;else process.env.MTEST_NETWORK_BINARY=old;};}

test('runtime identity failure rolls back service and lease before rejecting startup',async()=>{
 const root=await fresh(),restore=networkDirectory(root);
 try{await assert.rejects(startServer(root),/EISDIR/);await absent(root);await assert.rejects(readFile(path.join(root,'runtime/service.json')),{code:'ENOENT'});}
 finally{restore();await rm(root,{recursive:true,force:true});}
});

test('initialization failure also rolls back the lease',async()=>{
 const root=await fresh(),init=Service.prototype.init;Service.prototype.init=async function(){await this.store.init();throw Error('fixture init failure');};
 try{await assert.rejects(startServer(root),/fixture init failure/);await absent(root);}
 finally{Service.prototype.init=init;await rm(root,{recursive:true,force:true});}
});

test('rollback failure exposes an owner, keeps the lease, and retries owned cleanup',async()=>{
 const root=await fresh(),restore=networkDirectory(root),close=Service.prototype.close;let failed=true,attempts=0,owner:ServerStartupError['cleanup']|undefined;
 Service.prototype.close=async function(){attempts++;if(failed)throw Error('fixture close failure');await close.call(this);};
 try{
  await assert.rejects(startServer(root),error=>{assert.ok(error instanceof ServerStartupError);assert.equal(error.errors.length,2);owner=error.cleanup;return true;});
  assert.equal(JSON.parse(await readFile(path.join(root,'runtime/owner.json'),'utf8')).pid,process.pid);
  await assert.rejects(owner!.close(),/fixture close failure/);failed=false;await owner!.close();await absent(root);assert.equal(attempts,3);
 }finally{failed=false;if(owner)await owner.close();Service.prototype.close=close;restore();await rm(root,{recursive:true,force:true});}
});

test('publication failure closes the owned listener and releases the lease',async()=>{
 const root=await fresh();await mkdir(path.join(root,'runtime/service.json'),{recursive:true});let observed:http.Server|undefined,url='';const listen=http.Server.prototype.listen;
 http.Server.prototype.listen=function(this:http.Server,...args:any[]){observed=this;this.once('listening',()=>{const address=this.address();if(address&&typeof address==='object')url='http://127.0.0.1:'+address.port;});return listen.apply(this,args as any);} as typeof listen;
 try{
  await assert.rejects(startServer(root),/EISDIR/);assert.ok(observed);assert.equal(observed.listening,false);assert.ok(url);
  await assert.rejects(fetch(url+'/api/call',{signal:AbortSignal.timeout(500)}));await absent(root);
 }finally{http.Server.prototype.listen=listen;await rm(root,{recursive:true,force:true});}
});
