import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,mkdir,writeFile,rm} from 'node:fs/promises';
import {createHash,randomBytes} from 'node:crypto';
import path from 'node:path';
import os from 'node:os';
import {startProxySupervisor} from '../proxy-supervisor.js';

test('proxy starts only its verified system job once and refuses changed supervision',{skip:process.platform!=='darwin'},async()=>{
 const home=await mkdtemp(path.join(os.tmpdir(),'vilox-supervisor-')),root=path.join(home,'proxy-service'),label='dev.vilox.proxy.'+randomBytes(8).toString('hex'),plist=path.join(os.homedir(),'Library/LaunchAgents',label+'.plist'),text='owned supervisor fixture';
 const calls:string[][]=[];let present=false;const run=async(file:string,args:string[])=>{calls.push([file,...args]);if(file==='/usr/bin/plutil')return{stdout:JSON.stringify([process.execPath,path.join(root,'host.mjs')])};if(args[0]==='print'&&!present)throw Object.assign(Error('No job'),{code:113});return{stdout:''};};
 try{
  assert.equal(await startProxySupervisor(home,run),false);assert.deepEqual(calls,[]);await mkdir(root);await mkdir(path.dirname(plist),{recursive:true});await writeFile(plist,text,{flag:'wx',mode:0o600});
  await writeFile(path.join(root,'supervisor.json'),JSON.stringify({kind:'launchd',label,plist,sha256:createHash('sha256').update(text).digest('hex')}));
  assert.equal(await startProxySupervisor(home,run),true);assert.deepEqual(calls.map(row=>row[1]),['-extract','print','bootstrap']);calls.length=0;present=true;
  assert.equal(await startProxySupervisor(home,run),true);assert.deepEqual(calls.map(row=>row[1]),['-extract','print','kickstart']);calls.length=0;
  await writeFile(plist,'changed');await assert.rejects(startProxySupervisor(home,run),/configuration changed/);assert.deepEqual(calls,[]);
 }finally{await rm(plist,{force:true});await rm(home,{recursive:true,force:true});}
});
