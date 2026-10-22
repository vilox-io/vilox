import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp, mkdir, symlink, writeFile, readFile, copyFile, rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {join, resolve} from 'node:path';
import {fileURLToPath} from 'node:url';
import {spawn} from 'node:child_process';
import http from 'node:http';
const runner=fileURLToPath(new URL('../dist/runner.js',import.meta.url));
function child(args,env={}) {return new Promise((resolve,reject)=>{const p=spawn(process.execPath,[runner,...args],{env:{...process.env,...env},stdio:['ignore','pipe','pipe']});let stdout='',stderr='';p.stdout.on('data',x=>stdout+=x);p.stderr.on('data',x=>stderr+=x);p.on('error',reject);p.on('close',code=>resolve({code,stdout,stderr}));});}

test('collected author assertions and Worker context share exactly one pinned SDK after relocating the snapshot',async()=>{
 const root=await mkdtemp(join(tmpdir(),'vilox-author-runtime-'));const calls=[];const socket=join(root,'engine.sock');
 const server=http.createServer((req,res)=>{let raw='';req.on('data',x=>raw+=x);req.on('end',()=>{const r=JSON.parse(raw);calls.push(r);res.setHeader('content-type','application/json');res.end(JSON.stringify({result:{status:'pass'}}));});});
 try{
  await mkdir(join(root,'node_modules/@vilox'),{recursive:true});await symlink(fileURLToPath(new URL('..',import.meta.url)),join(root,'node_modules/@vilox/wright'),'dir');
  await writeFile(join(root,'identity.vilox.ts'),`import {test,expect} from '@vilox/wright';test('one SDK',{requires:{title:'ui'}},async context=>{await expect(context.ui.locator({id:'title'}),'title').toHaveText('Hello');});`);
  const snapshot=join(root,'snapshot.json'),input=join(root,'collect.json');await writeFile(input,JSON.stringify({root,entryPoints:['identity.vilox.ts'],config:{}}));
  const collected=await child(['collect',input,snapshot]);assert.equal(collected.code,0,collected.stderr);assert.equal(calls.length,0);
  const frozen=JSON.parse(await readFile(snapshot,'utf8'));const bundle=Buffer.from(frozen.bundle,'base64').toString();assert.match(bundle,/vilox:author-runtime/);assert.doesNotMatch(bundle,/instanceof Locator|function makeContext/);
  const elsewhere=join(root,'elsewhere');await mkdir(elsewhere);const moved=join(elsewhere,'snapshot.json');await copyFile(snapshot,moved);
  await new Promise(r=>server.listen(socket,r));
  const executed=await child(['attempt',moved,frozen.manifest[0].testId],{VILOX_SOCKET:socket,VILOX_ATTEMPT_TOKEN:'isolated-test-token',VILOX_WORKSPACE:'workspace',VILOX_ATTEMPT_ID:'attempt'});
  assert.equal(executed.code,0,executed.stderr+'\n'+executed.stdout);const result=JSON.parse(executed.stdout.trim().split('\n').at(-1));assert.deepEqual(result.failures,[]);
  assert.deepEqual(calls.map(x=>x.params.operation),['check.ui']);assert.equal(calls[0].params.params.obligationId,'title');assert.equal(calls[0].params.params.expected,'Hello');
 }finally{await new Promise(r=>server.close(r));await rm(root,{recursive:true,force:true});}
});
