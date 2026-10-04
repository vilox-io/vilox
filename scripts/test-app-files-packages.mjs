import assert from 'node:assert/strict';import {execFile} from 'node:child_process';import {promisify} from 'node:util';import {createHash} from 'node:crypto';
import {mkdir,writeFile,readFile,lstat,realpath} from 'node:fs/promises';import path from 'node:path';import {pathToFileURL} from 'node:url';
const repo=path.resolve(import.meta.dirname,'..'),exec=promisify(execFile),args=process.argv.slice(2);
if(args.length!==4||args[0]!=='--packages'||args[2]!=='--output')throw Error('Usage: test-app-files-packages.mjs --packages DIRECTORY --output NEW_DIRECTORY');
const packages=path.resolve(args[1]),output=path.resolve(args[3]),consumer=path.join(output,'consumer'),hash=bytes=>createHash('sha256').update(bytes).digest('hex');
await mkdir(path.dirname(output),{recursive:true});await mkdir(output,{mode:0o700});await mkdir(consumer,{mode:0o700});
const report={scope:'Fresh offline installed device/wright/cli npm packages, strict public types, real packaged local native engine and CLI/MCP catalog. No device/App/business/UI/download acceptance.',passed:false,closed:false,checks:[],cleanupErrors:[]};
const run=(file,argv,cwd=consumer)=>exec(file,argv,{cwd,timeout:120000,maxBuffer:8*1024*1024});
try{
 const manifest=JSON.parse(await readFile(path.join(packages,'manifest.json'),'utf8')),lock=JSON.parse(await readFile(path.join(repo,'package-lock.json'),'utf8')),dependencies={},packed={};report.packages=[];
 assert.equal(manifest.published,false);
 for(const name of ['device','wright','cli']){
  const item=manifest.packages.find(item=>item.name==='@vela/'+name);assert.ok(item);assert.equal(path.basename(item.file),item.file);
  const file=path.join(packages,item.file),bytes=await readFile(file);assert.equal('sha512-'+createHash('sha512').update(bytes).digest('base64'),item.integrity);assert.equal(bytes.length,item.bytes);
  const meta=JSON.parse((await run('tar',['-xOf',file,'package/package.json'])).stdout);assert.equal(meta.name,item.name);assert.equal(meta.version,item.version);
  dependencies[item.name]='file:'+file;packed['node_modules/'+item.name]={...meta,resolved:dependencies[item.name],integrity:item.integrity};report.packages.push({...item,sha256:hash(bytes)});
 }
 const devDependencies={'@types/node':lock.packages['node_modules/@types/node'].version,typescript:lock.packages['node_modules/typescript'].version};lock.packages['']={dependencies,devDependencies};
 for(const key of Object.keys(lock.packages))if(key.startsWith('packages/')||lock.packages[key].link)delete lock.packages[key];Object.assign(lock.packages,packed);
 await writeFile(path.join(consumer,'package.json'),JSON.stringify({private:true,type:'module',dependencies,devDependencies}));await writeFile(path.join(consumer,'package-lock.json'),JSON.stringify(lock));
 const installed=await run('npm',['install','--offline','--ignore-scripts','--no-audit','--no-fund']);await writeFile(path.join(output,'install.log'),installed.stdout+installed.stderr);report.checks.push('tgz integrity and fresh offline installation without workspace links');
 const smoke=String.raw`
import assert from 'node:assert/strict';import {readFile,writeFile,mkdir,lstat,realpath} from 'node:fs/promises';import {execFile} from 'node:child_process';import {promisify} from 'node:util';import {createHash} from 'node:crypto';import path from 'node:path';import {fileURLToPath} from 'node:url';
import {DeviceSessionClient,AppFileRequest,AppFilePreparation} from '@vela/device';import {DeviceClient} from '@vela/device/client';import {deviceMain} from '@vela/device/cli';import {CaseExecutor} from '@vela/wright';
import {Client} from '@modelcontextprotocol/sdk/client/index.js';import {StdioClientTransport} from '@modelcontextprotocol/sdk/client/stdio.js';
const consumer=process.cwd(),deviceRoot=fileURLToPath(new URL('../',import.meta.resolve('@vela/device'))),exec=promisify(execFile),hash=b=>createHash('sha256').update(b).digest('hex'),results=[];
for(const spec of ['@vela/device','@vela/device/client','@vela/device/protocol','@vela/device/selectors','@vela/device/integration','@vela/device/cli','@vela/wright','@vela/wright/strategy']){const resolved=fileURLToPath(import.meta.resolve(spec));assert.ok((await realpath(resolved)).startsWith(consumer+path.sep),spec);await import(spec);}
for(const name of ['device','wright','cli'])assert.equal((await lstat(path.join(consumer,'node_modules/@vela',name))).isSymbolicLink(),false);
await assert.rejects(import('@vela/device/runtime'),{code:'ERR_PACKAGE_PATH_NOT_EXPORTED'});assert.equal(typeof CaseExecutor,'function');for(const name of ['files','prepareFiles','releaseFiles'])assert.equal(typeof DeviceSessionClient.prototype[name],'function');
assert.equal(AppFileRequest.safeParse({operation:'read',path:'../outside'}).success,false);assert.equal(AppFilePreparation.safeParse({source:'harmony-debug-bundle'}).success,false);results.push('public exports and source-aware file lifecycle contracts resolve only from independent installed packages');
const assets=path.join(deviceRoot,'assets'),inventory=JSON.parse(await readFile(path.join(assets,'inventory.json'),'utf8')),manifest=JSON.parse(await readFile(path.join(assets,'app-files/manifest.json'),'utf8'));assert.equal(manifest.gateProtocol,1);
for(const key of ['darwin-arm64','linux-arm64','linux-amd64']){const target=manifest.targets[key],bytes=await readFile(path.join(assets,'app-files',target.file));assert.equal(bytes.length,target.bytes);assert.equal(hash(bytes),target.sha256);const row=inventory.files.find(row=>row.path==='app-files/'+target.file);assert.equal(row.sha256,target.sha256);assert.equal(row.bytes,target.bytes);}results.push('all three installed native targets match manifest and generated inventory');
const local=path.join(consumer,'native-owned-fixture');await mkdir(local,{mode:0o700});const bytes=Buffer.from([0,255,128,10,13,0]);await writeFile(path.join(local,'二进制 ; $(literal).bin'),bytes,{mode:0o600});const stat=await lstat(local,{bigint:true}),identity=stat.uid+':'+stat.dev+':'+stat.ino,owner='files_'+'c'.repeat(32);
const raw=(await exec(path.join(assets,'app-files/darwin-arm64/vela-app-files'),['--root',local,'--owner',owner,'--request-b64',Buffer.from(JSON.stringify({operation:'read',path:'二进制 ; $(literal).bin',maxBytes:4,timeoutMs:5000})).toString('base64'),'--root-id',identity],{timeout:10000})).stdout;const lines=raw.split('\n');assert.equal(lines.length,3);assert.equal(lines[2],'');const [header,result]=lines.slice(0,2).map(JSON.parse);assert.deepEqual(Object.keys(header).sort(),['owner','pid','protocol','uid']);assert.equal(header.owner,owner);assert.equal(header.uid,Number(stat.uid));assert.equal(result.bytes,4);assert.equal(result.truncated,true);assert.deepEqual(Buffer.from(result.data,'base64'),bytes.subarray(0,4));assert.equal(result.sha256,hash(bytes.subarray(0,4)));results.push('installed native executable returns exact bounded binary bytes/hash from an owned ordinary host fixture');
const workspace=path.join(consumer,'runtime');let mcp;
try{
 await deviceMain(['capabilities','--home',workspace]);
 mcp=new Client({name:'vela-independent-files',version:'1'});await mcp.connect(new StdioClientTransport({command:process.execPath,args:['--input-type=module','-e',"import {deviceMain} from '@vela/device/cli'; await deviceMain(['mcp','--home',"+JSON.stringify(workspace)+"]);"],cwd:consumer,stderr:'pipe'}));const tools=(await mcp.listTools()).tools;assert.equal(tools.find(t=>t.name==='device_files').annotations.readOnlyHint,true);for(const name of ['device_files_prepare','device_files_release'])assert.equal(tools.find(t=>t.name===name).annotations.readOnlyHint,false);results.push('independent CLI starts its owned empty daemon and MCP exposes strict readonly/explicit lifecycle tools');
}finally{await mcp?.close();const client=new DeviceClient(workspace);let pid;try{pid=(await client.call('info')).pid;assert.ok(Number.isSafeInteger(pid)&&pid>0&&pid!==process.pid);assert.equal((await client.call('shutdown')).sessionsClosed,true);}finally{client.close();}const until=Date.now()+5000;let ended=false;while(Date.now()<until){try{process.kill(pid,0);}catch(error){if(error.code==='ESRCH'){ended=true;break;}throw error;}await new Promise(resolve=>setTimeout(resolve,10));}assert.equal(ended,true,'owned daemon process did not exit');}
console.log(JSON.stringify({results,deviceRoot,source:consumer,daemonClosed:true}));
`;
 await writeFile(path.join(consumer,'smoke.mjs'),smoke);const result=await run(process.execPath,['smoke.mjs']);await writeFile(path.join(output,'smoke.log'),result.stdout+result.stderr);const observed=JSON.parse(result.stdout.trim().split('\n').at(-1));assert.equal(observed.daemonClosed,true);report.closed=true;report.checks.push(...observed.results);report.installedDeviceRoot=observed.deviceRoot;
 const types=`import {DeviceSessionClient,type AppFileCapture,type AppFilePrepared} from '@vela/device';
import {AppFileRequest,AppFilePreparation,AppFileMutationRequest,AppFileMutationOutcome,AppFilePullRequest,type AppFileReleased,type AppFileMutationOptions,type AppFilePullOptions,type AppFilePullOutcome,type AppFilePullChunk} from '@vela/device/protocol';
export async function contract(session:DeviceSessionClient){
 const prepared:AppFilePrepared=(await session.prepareFiles({timeoutMs:15000},'prepare')).value;
 if(prepared.source==='harmony-debug-bundle'){const scope:'device-staging'=prepared.temporaryScope;void scope;}
 else{
  // @ts-expect-error Android preparation does not claim device staging scope
  prepared.temporaryScope;
 }
 const pull:AppFilePullOptions={transferId:'transfer_'+'b'.repeat(32),operation:'pull',path:'cache/whole.bin',timeoutMs:120000};
 const whole:AppFilePullOutcome=(await session.pullFile(pull,'whole')).value;
 if(whole.state==='completed'){const bytes:string=whole.artifact.bytes;const atomic:false=whole.result.atomic;void bytes;void atomic;}
 const original:AppFilePullOutcome|undefined=(await session.filePullOutcome(pull.transferId)).value.outcome;
 const uncertain:AppFilePullOutcome[]=(await session.pendingFilePulls()).value.outcomes;
 const chunk:AppFilePullChunk=(await session.readFilePullChunk(pull.transferId,'0',65536)).value;
 const acknowledged:AppFilePullOutcome=(await session.acknowledgeFilePull(pull.transferId,true)).value;
 const removed:AppFilePullOutcome=(await session.removeFilePullArtifact(pull.transferId)).value;
 void original;void uncertain;void chunk;void acknowledged;void removed;void AppFilePullRequest;
 // @ts-expect-error Whole-file pull always requires explicit budget
 await session.pullFile({transferId:pull.transferId,operation:'pull',path:'cache/whole.bin'});
 // @ts-expect-error Full pull is not a preview with a truncation bound
 await session.pullFile({...pull,maxBytes:65536});
 // @ts-expect-error Offsets are exact decimal strings
 await session.readFilePullChunk(pull.transferId,0,65536);
 // @ts-expect-error Unknown pull acknowledgment requires explicit true
 await session.acknowledgeFilePull(pull.transferId,false);
 const capture:AppFileCapture=(await session.files({operation:'read',path:'cache/二进制.bin',maxBytes:1024},'read')).value;
 if(capture.operation==='read'){const bytes:number=capture.bytes;const hash:string=capture.sha256;void bytes;void hash;}
 const release:AppFileReleased=(await session.releaseFiles('release')).value;void release;
 // @ts-expect-error Arbitrary host roots are outside the public contract
 await session.files({operation:'read',path:'cache/file',root:'/etc'});
 const request:AppFileMutationOptions={mutationId:'mutation_'+'a'.repeat(32),operation:'mkdir',path:'cache/owned',parents:false,timeoutMs:5000};
 const outcome:AppFileMutationOutcome=(await session.mutateFiles(request,'mutation')).value;
 if(outcome.state==='completed'){const completed:true=outcome.result.completed;const atomic:false=outcome.result.atomic;void completed;void atomic;}
 const found:AppFileMutationOutcome|undefined=(await session.fileMutationOutcome(request.mutationId)).value.outcome;
 const pending:AppFileMutationOutcome[]=(await session.pendingFileMutations()).value.outcomes;
 const ack:AppFileMutationOutcome=(await session.acknowledgeFileMutation(request.mutationId,true)).value;void found;void pending;void ack;
 // @ts-expect-error Mutable operations cannot masquerade as a readonly request
 await session.files({operation:'remove',path:'cache/file'});
 // @ts-expect-error Mutation mode must be an explicit boolean
 await session.mutateFiles({mutationId:request.mutationId,operation:'mkdir',path:'cache/file',timeoutMs:5000});
 // @ts-expect-error mkdir cannot carry recursive removal semantics
 await session.mutateFiles({mutationId:request.mutationId,operation:'mkdir',path:'cache/file',parents:false,recursive:true,timeoutMs:5000});
 // @ts-expect-error Unknown outcomes require explicit acceptance
 await session.acknowledgeFileMutation(request.mutationId,false);
 // @ts-expect-error Preparation accepts only its declared options
 await session.prepareFiles({root:'/etc'});
}
void AppFileRequest;void AppFilePreparation;void AppFileMutationRequest;
`;
 await writeFile(path.join(consumer,'types.ts'),types);await writeFile(path.join(consumer,'tsconfig.json'),JSON.stringify({compilerOptions:{target:'ES2023',module:'NodeNext',moduleResolution:'NodeNext',types:['node'],strict:true,noEmit:true,skipLibCheck:false},include:['types.ts']}));
 const typed=await run(path.join(consumer,'node_modules/.bin/tsc'),['-p','tsconfig.json']);await writeFile(path.join(output,'strict-types.log'),typed.stdout+typed.stderr);report.checks.push('independently installed TypeScript with explicit Node types accepts strict public operations and rejects foreign roots/mutations/staging scope');report.passed=true;report.closed=true;
}catch(error){report.error=String(error.stack??error);if(error.stdout||error.stderr)await writeFile(path.join(output,'failure.log'),(error.stdout??'')+(error.stderr??''));}
finally{await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2)+'\n',{mode:0o600});console.log(JSON.stringify({output,passed:report.passed,closed:report.closed,checks:report.checks.length,error:report.error}));if(!report.passed)process.exitCode=1;}
