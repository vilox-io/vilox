import assert from 'node:assert/strict';
import {execFile,spawn} from 'node:child_process';
import {promisify} from 'node:util';
import {mkdir,readFile,writeFile} from 'node:fs/promises';
import {createHash,randomUUID} from 'node:crypto';
import path from 'node:path';
import {adbPath} from '../packages/device/dist/index.js';
import {DeviceLock} from '../packages/device/dist/lease.js';

// Foundation fixture only: writes are confined to a uniquely owned Compose Demo
// tool directory and a uniquely owned adb staging file. No Bilibili container IO.
if(process.argv.length!==3)throw Error('Usage: probe-app-files-android-gate.mjs NATIVE_ASSET_DIRECTORY');
const repo=path.resolve(import.meta.dirname,'..'),assets=path.resolve(process.argv[2]),root=path.resolve(repo,'../work/vela-enterprise-goal/app-files','android-gate-'+Date.now());
await mkdir(root,{recursive:true,mode:0o700});
const serial='emulator-5560',appId='dev.vela.demo.compose',adb=await adbPath(),exec=promisify(execFile),lock=new DeviceLock();
const owner='files_'+randomUUID().replaceAll('-',''),token=randomUUID().replaceAll('-',''),remote='/data/local/tmp/vela-'+owner,cache='code_cache/vela-'+owner,helper=cache+'/vela-app-files',gate=cache+'/gate';
const quote=value=>"'"+value.replaceAll("'","'\\''")+"'",sleep=ms=>new Promise(resolve=>setTimeout(resolve,ms));
const report={serial,appId,owner,scope:'Explicit temporary Compose Demo preparation and native gate lifecycle. No Bilibili writes/reads, UI actions, physical devices, trust/privilege changes or public-adapter acceptance.',phases:[],passed:false,closed:false,cleanupErrors:[]};
let user,uid,rootIdentity,gateIdentity,target,uploaded=false,cacheCreated=false,prepared=false,revoked=false,unconfirmed=false;
const active=new Set(),captures=[];
const shell=async args=>(await exec(adb,['-s',serial,'shell',args.map(quote).join(' ')],{timeout:15000,maxBuffer:1024*1024})).stdout.trim();
const app=args=>['run-as',appId,'--user',user,...args];
function start(args){
 const child=spawn(adb,['-s',serial,'exec-out',args.map(quote).join(' ')],{detached:true,stdio:['ignore','pipe','pipe']});active.add(child);
 let bytes=0;const stdout=[],stderr=[];let stopped=false;
 const stop=()=>{stopped=true;if(child.pid)try{process.kill(-child.pid,'SIGKILL');}catch(error){if(error.code!=='ESRCH')throw error;}};
 const timer=setTimeout(stop,15000);
 child.stdout.on('data',part=>{bytes+=part.length;if(bytes>131072)stop();else stdout.push(part);});child.stderr.on('data',part=>stderr.push(part));
 const done=new Promise((resolve,reject)=>{child.once('error',reject);child.once('close',(code,signal)=>{clearTimeout(timer);active.delete(child);resolve({code,signal,stopped,stdout:Buffer.concat(stdout).toString('utf8'),stderr:Buffer.concat(stderr).toString('utf8')});});});
 captures.push(done);return{child,done,stop,bytes:()=>bytes,text:()=>Buffer.concat(stdout).toString('utf8')};
}
function frames(output,expectedOwner=owner){
 assert.equal(output.signal,null);assert.equal(output.stopped,false);assert.equal(output.stderr,'');
 const lines=output.stdout.split('\n');assert.equal(lines.length,3);assert.equal(lines[2],'');
 const values=lines.slice(0,2).map(line=>JSON.parse(line));assert.deepEqual(Object.keys(values[0]).sort(),['owner','pid','protocol','uid']);
 assert.equal(values[0].owner,expectedOwner);assert.equal(values[0].uid,uid);assert.equal(values[0].protocol,1);assert.ok(Number.isSafeInteger(values[0].pid)&&values[0].pid>0);return values;
}
const readArgs=(request,expectedIdentity=gateIdentity)=>app(['./'+helper,'--root','.','--owner',owner,'--request-b64',Buffer.from(JSON.stringify(request)).toString('base64'),'--root-id',rootIdentity,'--gate',gate,'--gate-id',expectedIdentity,'--gate-token',token]);
const request={operation:'read',path:helper,maxBytes:1024,timeoutMs:5000};
async function control(mode){
 const output=await start(app(['./'+helper,'--'+mode+'-gate',gate,'--gate-id',gateIdentity,'--gate-token',token,'--owner',owner])).done;
 const result=frames(output)[1];assert.deepEqual(result,{gateIdentity,gateToken:token,protocol:1,state:mode==='revoke'?'revoked':'drained'});
 if(mode==='revoke')revoked=true;
 await writeFile(path.join(root,mode+'-'+Date.now()+'.json'),JSON.stringify(output,null,2)+'\n',{mode:0o600});return output;
}
try{
 await lock.acquire({file:(...parts)=>path.join(root,...parts)},serial);
 assert.equal(await shell(['getprop','ro.kernel.qemu']),'1');
 user=await shell(['am','get-current-user']);assert.match(user,/^\d+$/);
 assert.equal(await shell(['getprop','ro.product.cpu.abi']),'arm64-v8a');
 uid=Number(await shell(app(['id','-u'])));assert.ok(Number.isSafeInteger(uid)&&uid>0);
 rootIdentity=await shell(app(['stat','-c','%u:%d:%i','.']));assert.match(rootIdentity,/^\d+:\d+:\d+$/);assert.equal(Number(rootIdentity.split(':')[0]),uid);
 report.currentUser=user;report.appUid=uid;report.rootIdentity=rootIdentity;report.phases.push('selected simulator/current user/run-as identity');
 const manifest=JSON.parse(await readFile(path.join(assets,'manifest.json'),'utf8'));target=manifest.targets['linux-arm64'];
 assert.equal(manifest.protocol,1);assert.equal(manifest.kind,'vela-app-files');assert.equal(target.file,'linux-arm64/vela-app-files');
 const local=path.join(assets,target.file),bytes=await readFile(local);assert.equal(bytes.length,target.bytes);assert.equal(createHash('sha256').update(bytes).digest('hex'),target.sha256);report.helper=target;
 uploaded=true;await exec(adb,['-s',serial,'push',local,remote],{timeout:15000});await shell(['chmod','0755',remote]);assert.equal((await shell(['sha256sum',remote])).split(/\s+/)[0],target.sha256);
 cacheCreated=true;await shell(app(['mkdir',cache]));await shell(app(['cp',remote,helper]));await shell(app(['chmod','0755',helper]));assert.equal((await shell(app(['sha256sum',helper]))).split(/\s+/)[0],target.sha256);
 await shell(app(['sh','-c','umask 077; printf %s '+quote('vela-files-gate-v1 '+token+' active\n')+' > '+quote(gate)]));
 gateIdentity=await shell(app(['stat','-c','%u:%d:%i',gate]));assert.equal(Number(gateIdentity.split(':')[0]),uid);prepared=true;
 report.gateIdentity=gateIdentity;report.phases.push('explicit owned preparation; exact staged helper hash; gate mode0600');
 const normal=await start(readArgs(request)).done,normalResult=frames(normal)[1];assert.equal(normalResult.operation,'read');assert.equal(normalResult.bytes,1024);assert.equal(normalResult.truncated,true);assert.deepEqual(Buffer.from(normalResult.data,'base64'),bytes.subarray(0,1024));
 assert.equal(normalResult.sha256,createHash('sha256').update(bytes.subarray(0,1024)).digest('hex'));await control('drain');
 const repeated=frames(await start(readArgs(request)).done)[1];assert.equal(repeated.sha256,normalResult.sha256);await control('drain');report.phases.push('actual bounded binary read; exclusive drain; preparation reusable');
 // A substituted identity is refused before any container query.
 const refused=frames(await start(readArgs(request,'0:0:0')).done)[1];assert.equal(refused.error,'GATE_UNAVAILABLE');assert.equal(refused.data,undefined);report.phases.push('foreign gate identity refused without data');
 // Android mksh does not inherit an exec-opened fd without an explicit fd
 // redirection on the child command. Diagnostics may be merged into stdout.
 const holder=start(app(['sh','-c','exec 3<'+quote(gate)+'; flock -s 3 3<&3 || exit 1; printf "locked\\n"; cat /proc/$$/fdinfo/3; sleep 1.5; exec 3<&-; printf "closed\\n"']));
 for(let i=0;i<100&&!holder.text().startsWith('locked\n');i++)await sleep(10);
 if(!holder.text().startsWith('locked\n')){await writeFile(path.join(root,'remote-lock-holder.json'),JSON.stringify(await holder.done,null,2)+'\n',{mode:0o600});throw Error('Remote lock holder did not report explicit admission');}
 let drained=false;const pendingDrain=control('drain').then(value=>{drained=true;return value;},error=>{drained=true;return error;});await sleep(150);const drainReturnedEarly=drained;
 const holdOutput=await holder.done;await writeFile(path.join(root,'remote-lock-holder.json'),JSON.stringify(holdOutput,null,2)+'\n',{mode:0o600});assert.equal(drainReturnedEarly,false,'drain returned while an admitted remote reader remained');assert.ok(holdOutput.stdout.startsWith('locked\n')&&holdOutput.stdout.endsWith('closed\n'));assert.equal(holdOutput.code,0);const drainOutput=await pendingDrain;if(drainOutput instanceof Error)throw drainOutput;report.phases.push('actual remote kernel flock; drain waited for admitted reader descriptor close');
 // Already dispatched through adb, but still before its native owner frame.
 const delayed=start(app(['sh','-c','sleep 1; exec '+readArgs(request).slice(4).map(quote).join(' ')]));await sleep(150);assert.equal(delayed.bytes(),0);
 await control('revoke');const late=await delayed.done;const lateResult=frames(late)[1];assert.equal(lateResult.error,'GATE_REVOKED');assert.equal(lateResult.data,undefined);
 await writeFile(path.join(root,'delayed-launch.json'),JSON.stringify(late,null,2)+'\n',{mode:0o600});report.phases.push('pre-owner-frame dispatched launch refused after monotonic revocation');
 await control('revoke');assert.equal(frames(await start(readArgs(request)).done)[1].error,'GATE_REVOKED');report.phases.push('idempotent revoke; future read refused');
 assert.equal(await shell(app(['stat','-c','%u:%d:%i','.'])),rootIdentity);report.passed=true;
}catch(error){report.error=String(error);unconfirmed=!prepared;}
finally{
 if(prepared&&!revoked)try{await control('revoke');}catch(error){unconfirmed=true;report.cleanupErrors.push('Remote revocation unconfirmed: '+String(error));}
 for(const child of active){try{process.kill(-child.pid,'SIGKILL');}catch(error){if(error.code!=='ESRCH')report.cleanupErrors.push(String(error));}}
 await Promise.allSettled(captures);
 if(!unconfirmed){
  if(cacheCreated)try{assert.equal((await shell(app(['sha256sum',helper]))).split(/\s+/)[0],target.sha256);await shell(app(['rm',helper,gate]));await shell(app(['rmdir',cache]));}catch(error){report.cleanupErrors.push(String(error));}
  if(uploaded)try{assert.equal((await shell(['sha256sum',remote])).split(/\s+/)[0],target.sha256);await shell(['rm',remote]);}catch(error){report.cleanupErrors.push(String(error));}
  if(report.cleanupErrors.length===0)try{await lock.release();report.closed=true;}catch(error){report.cleanupErrors.push(String(error));}
 }
 if(!report.closed)report.retainedOwnership=true;
 await writeFile(path.join(root,'report.json'),JSON.stringify(report,null,2)+'\n',{mode:0o600});console.log(JSON.stringify({root,passed:report.passed,closed:report.closed,phases:report.phases.length,error:report.error,cleanupErrors:report.cleanupErrors}));
 if(!report.passed||!report.closed)process.exitCode=1;
}
