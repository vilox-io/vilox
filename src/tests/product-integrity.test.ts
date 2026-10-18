import assert from 'node:assert/strict';
import test from 'node:test';
import http from 'node:http';
import {request as httpRequest} from 'node:http';
import {mkdtemp,mkdir,writeFile,readFile,rm,unlink,symlink,access,cp,utimes} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {createHash} from 'node:crypto';
import {pathToFileURL} from 'node:url';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {runtimeIdentity} from '../runtime-identity.js';
import {exportRemoteReport,verifyReportExport} from '../report-export.js';
import {main} from '../workbench-cli.js';
import {startServer} from '../server.js';
import {Store} from '../store.js';
import {Service} from '../service.js';
import type {TestPlan,TestReport} from '@vilox/wright';
import {encodePng,nativeAssetsIdentity,type Driver,type Device} from '@vilox/device/integration';
import type {WorkspaceConnection} from '../workspace-connection.js';
import {ArtifactPathSchema,isArtifactPath} from '../artifact-path.js';
import {connectRemoteWorkspace} from '../remote-workspace.js';

const hash=(value:string|Buffer)=>createHash('sha256').update(value).digest('hex');
const temporary=()=>mkdtemp(path.join(os.tmpdir(),'vilox-product-integrity-'));

await test('artifact namespace rejects private DB traversal and filesystem aliases before reads or blob writes',async()=>{
 const root=await temporary(),store=new Store(root);await store.init();
 try{
  await store.put('sandbox','canary',{value:'isolated-artifact-test-only'});
  const source=await store.blob('owner','public.txt','public evidence');assert.equal((await store.readArtifact(source)).toString(),'public evidence');
  await mkdir(store.file('artifacts','owner','nested'));await writeFile(store.file('artifacts','owner','nested','flow.json'),'{}');assert.equal((await store.readArtifact('artifacts/owner/nested/flow.json')).toString(),'{}');
  const invalid=['artifacts/../workspace.sqlite','artifacts/owner/../../workspace.sqlite-wal','artifacts/owner/./public.txt','artifacts/./owner/public.txt','artifacts//owner/public.txt','artifacts/owner/..','artifacts/owner/.','artifacts/owner/public.txt/','/artifacts/owner/public.txt','artifacts/owner/back\\slash'];
  for(const relative of invalid){assert.equal(isArtifactPath(relative),false);assert.equal(ArtifactPathSchema.safeParse(relative).success,false);await assert.rejects(store.ownedArtifact(relative),/Invalid artifact path/);await assert.rejects(store.readArtifact(relative),/Invalid artifact path/);}
  for(const owner of ['.','..',''])await assert.rejects(store.blob(owner,'file','no write'),/Invalid artifact path/);
  for(const name of ['.','..',''])await assert.rejects(store.blob('owner',name,'no write'),/Invalid artifact path/);
  const privateDirectory=store.file('private-state');await mkdir(privateDirectory);await writeFile(path.join(privateDirectory,'private.txt'),'isolated private state');
  await symlink(privateDirectory,store.file('artifacts','alias-private'));await assert.rejects(store.ownedArtifact('artifacts/alias-private/private.txt'),/canonical namespace/);await assert.rejects(store.blob('alias-private','escaped.txt','no write'),/canonical namespace/);await assert.rejects(access(path.join(privateDirectory,'escaped.txt')),{code:'ENOENT'});
  await symlink(store.file('workspace.sqlite'),store.file('artifacts','owner','database-link'));await assert.rejects(store.ownedArtifact('artifacts/owner/database-link'),/owned regular file/);
  const other=new Store(path.join(root,'namespace-alias'));await other.init();
  try{await symlink(privateDirectory,other.file('artifacts'));await assert.rejects(other.blob('new-owner','escaped.txt','no write'),/canonical namespace/);await assert.rejects(access(path.join(privateDirectory,'new-owner')),{code:'ENOENT'});}finally{other.close();}
 }finally{store.close();await rm(root,{recursive:true,force:true});}
});

await test('artifact describe and encoded-slash HTTP download share the canonical contract with remote consumers',async()=>{
 const root=await temporary(),name='VILOX_ARTIFACT_NAMESPACE_TOKEN',previous=process.env[name];let owner:Awaited<ReturnType<typeof startServer>>|undefined,remote:WorkspaceConnection|undefined;
 try{
  owner=await startServer(root);await owner.service.store.put('sandbox','canary',{value:'isolated-artifact-test-only'});
  const info=await(await fetch(owner.url+'/api/call',{method:'POST',headers:{Authorization:'Bearer '+owner.token,'Content-Type':'application/json'},body:JSON.stringify({method:'service.info'})})).json() as {buildId:string};
  const source=await owner.service.store.blob('owner','public.txt','public evidence'),headers={Authorization:'Bearer '+owner.token,'X-Vilox-Runtime':info.buildId};
  const invalid=['artifacts/../workspace.sqlite','artifacts/owner/../../workspace.sqlite-wal','artifacts/owner/./public.txt','artifacts//owner/public.txt'];
  for(const relative of invalid){
   await assert.rejects(owner.service.call('artifact.describe',{paths:[relative]}),/Invalid artifact path/);
   const download:Response=await fetch(owner.url+'/artifact/'+encodeURIComponent(relative),{headers});assert.equal(download.status,400);assert.equal((await download.text()).includes('isolated-artifact-test-only'),false);
  }
  const valid=await fetch(owner.url+'/artifact/'+encodeURIComponent(source),{headers});assert.equal(valid.status,200);assert.equal(await valid.text(),'public evidence');
  const [descriptor]=await owner.service.call<any[]>('artifact.describe',{paths:[source]});assert.equal(descriptor.path,source);assert.equal(descriptor.sha256,hash('public evidence'));
  process.env[name]=owner.token;remote=await connectRemoteWorkspace({url:owner.url,tokenEnv:name});
  for(const relative of invalid)await assert.rejects(remote.artifact!(relative,descriptor),/Invalid DeviceHost artifact identity/);
  assert.equal((await remote.artifact!(source,descriptor)).toString(),'public evidence');
 }finally{await remote?.close();await owner?.close();if(previous===undefined)delete process.env[name];else process.env[name]=previous;await rm(root,{recursive:true,force:true});}
});

await test('runtime identity covers the owning Workbench version and plugin configuration, alongside dependency sources',async()=>{
 const root=await temporary();
 try{
  const dist=path.join(root,'dist');await mkdir(dist);await writeFile(path.join(dist,'index.js'),'export const product = true;');
  const manifest={name:'@vilox/workbench',version:'1.0.0',viloxProfiles:{}};
  await writeFile(path.join(root,'package.json'),JSON.stringify(manifest));const initial=await runtimeIdentity(dist,{},{});
  await writeFile(path.join(root,'package.json'),JSON.stringify({...manifest,version:'1.0.1'}));const version=await runtimeIdentity(dist,{},{});assert.notEqual(version,initial);
  await writeFile(path.join(root,'package.json'),JSON.stringify({...manifest,version:'1.0.1',viloxProfiles:{test:{module:'./dist/test.js'}}}));assert.notEqual(await runtimeIdentity(dist,{},{}),version);
 }finally{await rm(root,{recursive:true,force:true});}
});

async function nativeFixture(root:string,content:Record<string,string|Buffer>){
 const files=[];await mkdir(root,{recursive:true});
 for(const [relative,value] of Object.entries(content)){
  const file=path.join(root,...relative.split('/')),bytes=Buffer.from(value);await mkdir(path.dirname(file),{recursive:true});await writeFile(file,bytes);files.push({path:relative,bytes:bytes.length,sha256:hash(bytes)});
 }
 const manifest={schema:1,kind:'vilox-native-assets',files};await writeFile(path.join(root,'inventory.json'),JSON.stringify(manifest));return manifest;
}

await test('Core identity survives relocation and ignores ambient profiles while declared hoisted profiles remain guarded',async()=>{
 const root=await temporary(),ambient=path.join(root,'ambient'),product=path.join(ambient,'product'),dist=path.join(product,'dist'),moved=path.join(root,'relocated'),assets=path.join(root,'native');
 const keys=['VILOX_DEVICE_ASSETS','VILOX_NETWORK_BINARY','VILOX_HELPER_APK','VILOX_DISABLE_PROFILES'] as const,previous=Object.fromEntries(keys.map(key=>[key,process.env[key]]));
 const core={name:'@vilox/workbench',version:'1.9.0',type:'module',viloxProfiles:{}},declared={...core,optionalDependencies:{'@vilox/profile-bilibili':'1.9.0'},viloxProfiles:{bilibili:{module:'./dist/profile-bilibili-plugin.js',export:'createBilibiliProductPlugin'}}};
 const pkg=async(base:string,name:string,value:string)=>{const directory=path.join(base,'node_modules',name);await mkdir(path.join(directory,'dist'),{recursive:true});await writeFile(path.join(directory,'package.json'),JSON.stringify({name,version:'1.9.0',type:'module',exports:'./dist/index.js'}));await writeFile(path.join(directory,'dist/index.js'),value);return directory;};
 try{
  await mkdir(dist,{recursive:true});await writeFile(path.join(product,'package.json'),JSON.stringify(core));await writeFile(path.join(dist,'profile-bilibili-plugin.js'),'export function createBilibiliProductPlugin(){}');
  const source=(await readFile(new URL('../runtime-identity.js',import.meta.url),'utf8')).replace("'./native-assets.js'",JSON.stringify(new URL('../native-assets.js',import.meta.url).href)).replace("'@vilox/device/integration'",JSON.stringify(import.meta.resolve('@vilox/device/integration')));
  await writeFile(path.join(dist,'runtime-identity.mjs'),source);
  for(const name of ['@vilox/device','@vilox/wright'])await pkg(product,name,'export const required = true;');
  const profile=await pkg(ambient,'@vilox/profile-bilibili','export const revision = 1;');
  await nativeFixture(assets,{'Runner':'native'});await writeFile(path.join(root,'network'),'network');await writeFile(path.join(root,'helper.apk'),'helper');
  process.env.VILOX_DEVICE_ASSETS=assets;process.env.VILOX_NETWORK_BINARY=path.join(root,'network');process.env.VILOX_HELPER_APK=path.join(root,'helper.apk');
  const inside=await import(pathToFileURL(path.join(dist,'runtime-identity.mjs')).href) as typeof import('../runtime-identity.js');
  const initial=await inside.runtimeIdentity(),coreGuard=await inside.RuntimeInstallGuard.capture();
  await writeFile(path.join(profile,'dist/index.js'),'export const revision = 2;');assert.equal(await inside.runtimeIdentity(),initial);await coreGuard.guard.assert();
  await cp(product,moved,{recursive:true});const outside=await import(pathToFileURL(path.join(moved,'dist/runtime-identity.mjs')).href) as typeof import('../runtime-identity.js');assert.equal(await outside.runtimeIdentity(),initial,'Identical Core bytes must not depend on an ancestor optional package');
  await writeFile(path.join(product,'package.json'),JSON.stringify(declared));await assert.rejects(coreGuard.guard.assert(),/runtime installation changed/);
  const bound=await inside.runtimeIdentity(),profileGuard=await inside.RuntimeInstallGuard.capture(),explicit=await inside.runtimeIdentity(undefined,{},{});
  process.env.VILOX_DISABLE_PROFILES='1';assert.equal(await inside.runtimeIdentity(),bound,'Disabling profile loading does not change installation content');
  await writeFile(path.join(profile,'dist/index.js'),'export const revision = 3;');assert.notEqual(await inside.runtimeIdentity(),bound);assert.equal(await inside.runtimeIdentity(undefined,{},{}),explicit);await assert.rejects(profileGuard.guard.assert(),/runtime installation changed/);
  const beforeManifest=await inside.runtimeIdentity(),manifestGuard=await inside.RuntimeInstallGuard.capture();await writeFile(path.join(profile,'package.json'),JSON.stringify({name:'@vilox/profile-bilibili',version:'1.9.1',type:'module',exports:'./dist/index.js'}));assert.notEqual(await inside.runtimeIdentity(),beforeManifest);await assert.rejects(manifestGuard.guard.assert(),/runtime installation changed/);
  const farther=await pkg(root,'@vilox/profile-bilibili','export const unused = true;'),selectedGuard=await inside.RuntimeInstallGuard.capture();await writeFile(path.join(farther,'package.json'),JSON.stringify({name:'@vilox/profile-bilibili',version:'unused'}));await selectedGuard.guard.assert();
  await pkg(product,'@vilox/profile-bilibili','export const nearer = true;');await assert.rejects(selectedGuard.guard.assert(),/runtime installation changed/);await rm(farther,{recursive:true,force:true});
  await writeFile(path.join(moved,'package.json'),JSON.stringify(declared));const absent=await outside.runtimeIdentity(),absentGuard=await outside.RuntimeInstallGuard.capture();assert.match(absent,/^[a-f0-9]{64}$/);
  const globalRoot=path.join(root,'global'),globalProfile=await pkg(globalRoot,'@vilox/profile-bilibili','export const unused = true;'),moduleUrl=pathToFileURL(path.join(moved,'dist/runtime-identity.mjs')).href;
  const ignoredGlobal=await promisify(execFile)(process.execPath,['--input-type=module','-e',`import {runtimeIdentity,RuntimeInstallGuard} from ${JSON.stringify(moduleUrl)};import {writeFile} from 'node:fs/promises';const saved=await RuntimeInstallGuard.capture();await writeFile(${JSON.stringify(path.join(globalProfile,'package.json'))},JSON.stringify({name:'@vilox/profile-bilibili',version:'changed-global'}));await saved.guard.assert();console.log(await runtimeIdentity());`],{env:{...process.env,NODE_PATH:path.join(globalRoot,'node_modules')},timeout:30000});assert.equal(ignoredGlobal.stdout.trim(),absent,'CJS global paths must not participate in ESM profile identity or guards');
  await pkg(moved,'@vilox/profile-bilibili','export const revision = 3;');await assert.rejects(absentGuard.guard.assert(),/runtime installation changed/);
  // Startup identity belongs to its process. After a guard refusal, a fresh
  // owner must discover the installed package without relabelling the old one.
  const fresh=await promisify(execFile)(process.execPath,['--input-type=module','-e',`import {runtimeIdentity} from ${JSON.stringify(pathToFileURL(path.join(moved,'dist/runtime-identity.mjs')).href)};console.log(await runtimeIdentity());`],{env:process.env,timeout:30000});assert.notEqual(fresh.stdout.trim(),absent);
  await writeFile(path.join(moved,'package.json'),'{invalid');await assert.rejects(outside.runtimeIdentity(),SyntaxError);
 }finally{for(const key of keys)if(previous[key]===undefined)delete process.env[key];else process.env[key]=previous[key];await rm(root,{recursive:true,force:true});}
});

await test('runtime identity binds verified native bytes, changes after restaging, and stays identical when equivalent assets move',async()=>{
 const root=await temporary(),assets=path.join(root,'assets'),moved=path.join(root,'equivalent-assets'),dist=path.join(root,'dist'),previous=process.env.VILOX_DEVICE_ASSETS;
 try{
  await mkdir(dist);await writeFile(path.join(dist,'index.js'),'export const unchanged=true;');await writeFile(path.join(root,'package.json'),JSON.stringify({name:'@vilox/workbench',version:'1.0.1'}));
  const contents={'ios-wda/simulator/Products/Runner':'original-native','vilox-helper.apk':'helper','scrcpy-server.jar':'capture'};
  await nativeFixture(assets,contents);process.env.VILOX_DEVICE_ASSETS=assets;const initial=await runtimeIdentity(dist,undefined,{}),identity=await nativeAssetsIdentity();
  await cp(assets,moved,{recursive:true});process.env.VILOX_DEVICE_ASSETS=moved;assert.equal(await runtimeIdentity(dist,undefined,{}),initial);assert.deepEqual(await nativeAssetsIdentity(),identity);
  process.env.VILOX_DEVICE_ASSETS=assets;await writeFile(path.join(assets,'ios-wda/simulator/Products/Runner'),'modified-native');
  await assert.rejects(runtimeIdentity(dist,undefined,{}),(error:any)=>error.code==='NATIVE_ASSETS_INVALID'&&/bytes\/hash differs/.test(error.message));
  await nativeFixture(assets,{...contents,'ios-wda/simulator/Products/Runner':'modified-native'});assert.notEqual(await runtimeIdentity(dist,undefined,{}),initial);
  process.env.VILOX_DEVICE_ASSETS=path.join(root,'missing-assets');assert.match(await runtimeIdentity(dist,{},{}),/^[a-f0-9]{64}$/,'Explicit isolated native-file inputs must not read installed assets');
 }finally{if(previous===undefined)delete process.env.VILOX_DEVICE_ASSETS;else process.env.VILOX_DEVICE_ASSETS=previous;await rm(root,{recursive:true,force:true});}
});

await test('native assets reject missing or stale inventories, unsafe paths, duplicate members and extra files',async()=>{
 const root=await temporary(),assets=path.join(root,'assets'),contents={'nested/Runner':'native'};
 try{
  const manifest=await nativeFixture(assets,contents),inventory=path.join(assets,'inventory.json'),save=(value:unknown)=>writeFile(inventory,JSON.stringify(value));
  await unlink(inventory);await assert.rejects(nativeAssetsIdentity(assets),/current inventory\.json is required/);await save(manifest);
  for(const change of [{...manifest,schema:0},{...manifest,unexpected:true},{...manifest,files:[]},{...manifest,files:[{...manifest.files[0],unexpected:true}]},{...manifest,files:[manifest.files[0],manifest.files[0]]},{...manifest,files:[{...manifest.files[0],path:'inventory.json'}]}]){await save(change);await assert.rejects(nativeAssetsIdentity(assets),(error:any)=>error.code==='NATIVE_ASSETS_INVALID');}
  for(const relative of ['../outside','nested/../Runner','nested//Runner','nested/./Runner','/outside','C:\\outside','C:outside','nested/Runner:stream','nested/Runner.','nested/Runner ','nested\\Runner','nested/Runner/','nested/Runner\0']){await save({...manifest,files:[{...manifest.files[0],path:relative}]});await assert.rejects(nativeAssetsIdentity(assets),/canonical and relative/);}
  await save(manifest);await writeFile(path.join(assets,'extra-native'),'unlisted');await assert.rejects(nativeAssetsIdentity(assets),/file membership differs/);await unlink(path.join(assets,'extra-native'));
  await unlink(path.join(assets,'nested/Runner'));await assert.rejects(nativeAssetsIdentity(assets),/file membership differs/);
 }finally{await rm(root,{recursive:true,force:true});}
});

await test('native assets reject directory and file aliases and do not trust a claimed digest',async()=>{
 const root=await temporary(),assets=path.join(root,'assets');
 try{
  const manifest=await nativeFixture(assets,{'nested/Runner':'native'}),file=path.join(assets,'nested/Runner');
  await symlink(assets,path.join(root,'root-alias'));await assert.rejects(nativeAssetsIdentity(path.join(root,'root-alias')),/regular directory/);
  const outside=path.join(root,'outside');await mkdir(outside);await writeFile(path.join(outside,'Runner'),'native');await unlink(file);await symlink(path.join(outside,'Runner'),file);await assert.rejects(nativeAssetsIdentity(assets),/regular file or directory/);
  await unlink(file);await rm(path.join(assets,'nested'),{recursive:true});await symlink(outside,path.join(assets,'nested'));await assert.rejects(nativeAssetsIdentity(assets),/regular file or directory/);
  await unlink(path.join(assets,'nested'));await nativeFixture(assets,{'nested/Runner':'native'});await writeFile(path.join(assets,'inventory.json'),JSON.stringify({...manifest,files:[{...manifest.files[0],sha256:'0'.repeat(64)}]}));await assert.rejects(nativeAssetsIdentity(assets),/bytes\/hash differs/);
 }finally{await rm(root,{recursive:true,force:true});}
});

await test('native byte verification refuses file drift while its declared content stays unchanged',async()=>{
 const root=await temporary(),assets=path.join(root,'assets'),file=path.join(assets,'Runner');let stopped=false,writer:Promise<void>|undefined;
 try{
  await nativeFixture(assets,{'Runner':Buffer.alloc(4*1024*1024,1)});
  writer=(async()=>{while(!stopped){await utimes(file,new Date(),new Date());await new Promise(resolve=>setImmediate(resolve));}})();
  await assert.rejects(nativeAssetsIdentity(assets),(error:any)=>error.code==='NATIVE_ASSETS_INVALID'&&/changed/.test(error.message));
 }finally{stopped=true;await writer;await rm(root,{recursive:true,force:true});}
});

await test('native identity keeps actual network and explicit helper overrides in the host identity',async()=>{
 const root=await temporary(),assets=path.join(root,'assets'),dist=path.join(root,'dist'),keys=['VILOX_DEVICE_ASSETS','VILOX_NETWORK_BINARY','VILOX_HELPER_APK'] as const,previous=Object.fromEntries(keys.map(key=>[key,process.env[key]]));
 try{
  await mkdir(dist);await nativeFixture(assets,{'Runner':'native'});await writeFile(path.join(root,'network'),'first-network');await writeFile(path.join(root,'helper.apk'),'first-helper');
  process.env.VILOX_DEVICE_ASSETS=assets;process.env.VILOX_NETWORK_BINARY=path.join(root,'network');process.env.VILOX_HELPER_APK=path.join(root,'helper.apk');
  const initial=await runtimeIdentity(dist,undefined,{});await writeFile(path.join(root,'network'),'second-network');const network=await runtimeIdentity(dist,undefined,{});assert.notEqual(network,initial);await writeFile(path.join(root,'helper.apk'),'second-helper');assert.notEqual(await runtimeIdentity(dist,undefined,{}),network);
 }finally{for(const key of keys)if(previous[key]===undefined)delete process.env[key];else process.env[key]=previous[key];await rm(root,{recursive:true,force:true});}
});

async function reportFixture(root:string,schemaPath?:string,pixel?:{baseline:Buffer;actual:Buffer}){
 const device:Device={id:'integrity-fixture',name:'Integrity fixture',platform:'android',kind:'simulator',status:'device'},appId='dev.vilox.demo';
 let sequence=0;
 const driver:Driver={device,launch:async()=>{},appIdentity:async()=>({appId,contentIdentity:{algorithm:'sha256',scope:'installed-bundle',digest:'a'.repeat(64),files:1}}),act:async()=>{},observe:async()=>({id:`observation_${++sequence}`,deviceId:device.id,appId,at:new Date().toISOString(),width:pixel?2:200,height:pixel?2:300,...(pixel?{screenshot:pixel.actual.toString('base64')}:{ }),tree:'',treeComplete:false,elements:[]}),createRecording:()=>({start:async()=>{},quiesce:()=>{},stop:async()=>({artifacts:[],source:'fixture',mode:'native',completeness:'partial'})}),close:async()=>{}};
 const store=new Store(path.join(root,'workspace')),service=new Service(store,{profilePlugins:[],deviceAllocator:{list:async()=>[device],open:()=>driver,acquire:async()=>async()=>{}}});
 await service.init();
 try{
  const baseline=pixel?await store.blob('existing-baseline','source.png',pixel.baseline):undefined;
  const checks=pixel?[{id:'pixels',kind:'screenshot',description:'Frozen pixels',screenshot:{reference:baseline,sha256:hash(pixel.baseline),options:{pixelThreshold:0,timeoutMs:0}}}]:[{id:'app',kind:'foreground',description:'App identity',target:appId,expected:appId}];
  const plan=await service.call<TestPlan>('plan.create',{project:{id:'integrity',name:'Integrity',platform:'android',appId,...(schemaPath?{schemaPath}:{})},request:{projectId:'integrity',title:pixel?'Frozen pixels':'Foreground',goal:'Check selected app',cases:[{id:pixel?'pixels':'foreground',title:pixel?'Frozen pixels':'Foreground',goal:pixel?'Pixel identity':'App identity',steps:[{id:'wait',title:'Wait',action:{type:'wait',milliseconds:0}}],checks}]}});
  const report=await service.call<TestReport>('run.execute',{planId:plan.id,deviceId:device.id});assert.equal(report.verdict,pixel?'failed':'passed');
  return{service,store,report,trace:await service.call<any>('report.trace',{id:report.id}),close:async()=>{await service.close();store.close();}};
 }catch(error){await service.close();store.close();throw error;}
}

await test('evidence verifier requires unique genuine documents and binds the report/attempt/spec/plan while accepting no-artifact reports',async()=>{
 const root=await temporary();let fixture:Awaited<ReturnType<typeof reportFixture>>|undefined;
 try{
  fixture=await reportFixture(root);assert.deepEqual(fixture.trace.artifacts,[]);
  const directory=path.join(root,'export');await fixture.service.call('report.export',{id:fixture.report.id,directory});assert.equal((await verifyReportExport(directory)).verified,true);
  const original=JSON.parse(await readFile(path.join(directory,'manifest.json'),'utf8'));
  const originalHtml=await readFile(path.join(directory,'index.html'),'utf8');
  const save=(manifest:unknown)=>writeFile(path.join(directory,'manifest.json'),JSON.stringify(manifest));
  await save({format:'vilox-evidence',reportId:'invented',artifacts:[],documents:[]});await assert.rejects(verifyReportExport(directory));
  await save({...original,documents:[original.documents[0],original.documents[0]]});await assert.rejects(verifyReportExport(directory),/duplicate|missing/);
  await save({...original,reportId:'another_report'});await assert.rejects(verifyReportExport(directory),/ownership differs/);
  const differentHtml=originalHtml.replace(`<title>Vilox ${fixture.report.id}</title>`,'<title>Vilox different_report</title>');await writeFile(path.join(directory,'index.html'),differentHtml);await save({...original,documents:original.documents.map((entry:any)=>entry.file==='index.html'?{...entry,sha256:hash(differentHtml)}:entry)});await assert.rejects(verifyReportExport(directory),/HTML\/report ownership differs/);await writeFile(path.join(directory,'index.html'),originalHtml);
  const trace=JSON.parse(await readFile(path.join(directory,'trace.json'),'utf8'));trace.spec.planId='different_plan';const changed=JSON.stringify(trace);await writeFile(path.join(directory,'trace.json'),changed);
  await save({...original,documents:original.documents.map((entry:any)=>entry.file==='trace.json'?{...entry,sha256:hash(changed)}:entry)});await assert.rejects(verifyReportExport(directory),/ownership differs/);
  await writeFile(path.join(directory,'trace.json'),JSON.stringify(fixture.trace,null,2));await save(original);await unlink(path.join(directory,'index.html'));await assert.rejects(verifyReportExport(directory));
 }finally{await fixture?.close();await rm(root,{recursive:true,force:true});}
});

await test('evidence verifier checks exact artifact membership, duplicate identities and owned regular files, including extensionless attachments',async()=>{
 const root=await temporary();let fixture:Awaited<ReturnType<typeof reportFixture>>|undefined;
 try{
  fixture=await reportFixture(root);
  const source=`artifacts/${fixture.trace.attempt.id}/attachment`,bytes=Buffer.from('extensionless evidence');
  const trace={...fixture.trace,artifacts:[source]},directory=path.join(root,'export');
  const connection:WorkspaceConnection={mode:'remote',url:'http://fixture',launchUrl:'http://fixture',close:async()=>{},call:async<T>(method:string)=>method==='report.trace'?trace as T:[{path:source,size:bytes.length,sha256:hash(bytes)}] as T,artifact:async()=>bytes};
  await exportRemoteReport(connection,fixture.report.id,directory);assert.equal((await verifyReportExport(directory)).artifacts,1);
  const manifest=JSON.parse(await readFile(path.join(directory,'manifest.json'),'utf8')),save=(value:unknown)=>writeFile(path.join(directory,'manifest.json'),JSON.stringify(value));
  let privateRequested=false;
  const traversal='artifacts/owner/../../workspace.sqlite-wal',unsafe:WorkspaceConnection={...connection,call:async<T>()=>({...trace,artifacts:[traversal]}) as T,artifact:async()=>{privateRequested=true;return bytes;}};
  await assert.rejects(exportRemoteReport(unsafe,fixture.report.id,path.join(root,'unsafe-export')),/Invalid artifact path/);assert.equal(privateRequested,false);
  await save({...manifest,artifacts:manifest.artifacts.map((entry:any)=>({...entry,source:traversal}))});await assert.rejects(verifyReportExport(directory),/Invalid artifact path/);
  await save({...manifest,artifacts:[]});await assert.rejects(verifyReportExport(directory),/artifact or result identities differ/);
  await save({...manifest,artifacts:[manifest.artifacts[0],manifest.artifacts[0]]});await assert.rejects(verifyReportExport(directory),/duplicate/);
  await save(manifest);const outside=path.join(root,'outside-evidence');await writeFile(outside,bytes);await unlink(path.join(directory,manifest.artifacts[0].file));await symlink(outside,path.join(directory,manifest.artifacts[0].file));await assert.rejects(verifyReportExport(directory),/owned regular file/);
 }finally{await fixture?.close();await rm(root,{recursive:true,force:true});}
});

await test('declarative pixel exports include borrowed baseline and diff, and cannot omit recorded proof by rehashing inventory documents',async()=>{
 const root=await temporary(),baseline=encodePng(2,2,Buffer.alloc(16,255)),actual=encodePng(2,2,Buffer.alloc(16,0));let fixture:Awaited<ReturnType<typeof reportFixture>>|undefined;
 try{
  fixture=await reportFixture(root,undefined,{baseline,actual});const trace=fixture.trace,row=trace.rows.find((event:any)=>event.type==='screenshot_comparison');assert.ok(row);assert.equal(row.data.passed,false);
  const references=[row.data.baseline,row.data.actual,row.data.diff];assert.ok(references.every(source=>typeof source==='string'&&trace.artifacts.includes(source)));assert.equal(trace.evidence.artifacts.includes(row.data.baseline),false,'An existing Store baseline is borrowed outside current attempt artifacts');assert.equal(row.baseline,row.data.baseline);assert.equal(row.diff,row.data.diff);
  const directory=path.join(root,'pixel-export');await fixture.service.call('report.export',{id:fixture.report.id,directory});assert.equal((await verifyReportExport(directory)).verified,true);
  const manifest=JSON.parse(await readFile(path.join(directory,'manifest.json'),'utf8')),exported=JSON.parse(await readFile(path.join(directory,'trace.json'),'utf8')),removed=new Set([row.data.baseline,row.data.diff]);
  for(const source of references){const artifact=manifest.artifacts.find((entry:any)=>entry.source===source);assert.ok(artifact);assert.equal(hash(await readFile(path.join(directory,artifact.file))),row.data[source===row.data.baseline?'baselineHash':source===row.data.actual?'actualHash':'diffHash']);}
  exported.artifacts=exported.artifacts.filter((source:string)=>!removed.has(source));exported.evidence.artifacts=exported.evidence.artifacts.filter((source:string)=>!removed.has(source));for(const artifact of manifest.artifacts)if(removed.has(artifact.source))await unlink(path.join(directory,artifact.file));manifest.artifacts=manifest.artifacts.filter((entry:any)=>!removed.has(entry.source));
  const altered=JSON.stringify(exported);await writeFile(path.join(directory,'trace.json'),altered);manifest.documents=manifest.documents.map((document:any)=>document.file==='trace.json'?{...document,sha256:hash(altered)}:document);await writeFile(path.join(directory,'manifest.json'),JSON.stringify(manifest));
  assert.equal(exported.rows.find((event:any)=>event.type==='screenshot_comparison').data.baselineHash,row.data.baselineHash);await assert.rejects(verifyReportExport(directory),/Recorded evidence artifact is missing/);
  let copied=0;const incomplete:WorkspaceConnection={mode:'remote',url:'http://fixture',launchUrl:'http://fixture',close:async()=>{},call:async<T>(method:string)=>method==='report.trace'?exported as T:[] as T,artifact:async()=>{copied++;return Buffer.alloc(0);}};
  await assert.rejects(exportRemoteReport(incomplete,fixture.report.id,path.join(root,'incomplete-writer')),/Recorded evidence artifact is missing/);assert.equal(copied,0,'Incomplete references must fail before any download/copy');
  const complete=path.join(root,'pixel-tamper');await fixture.service.call('report.export',{id:fixture.report.id,directory:complete});const completeManifest=JSON.parse(await readFile(path.join(complete,'manifest.json'),'utf8')),baselineEntry=completeManifest.artifacts.find((entry:any)=>entry.source===row.data.baseline);
  await writeFile(path.join(complete,baselineEntry.file),actual);baselineEntry.sha256=hash(actual);baselineEntry.size=actual.length;await writeFile(path.join(complete,'manifest.json'),JSON.stringify(completeManifest));await assert.rejects(verifyReportExport(complete),/recorded evidence hash/);
  await writeFile(fixture.store.file(row.data.baseline),actual);await assert.rejects(fixture.service.call('report.trace',{id:fixture.report.id}),/recorded evidence hash/);await writeFile(fixture.store.file(row.data.baseline),baseline);
 }finally{await fixture?.close();await rm(root,{recursive:true,force:true});}
});

await test('local and remote schema exports pin the compiled graph across copies and offline verification',async()=>{
 const root=await temporary();let fixture:Awaited<ReturnType<typeof reportFixture>>|undefined;
 try{
  const schema=path.join(root,'response.proto');await writeFile(schema,'syntax = "proto3"; package vilox.integrity; message Response { string value = 1; }');
  fixture=await reportFixture(root,schema);
  const trace=fixture.trace,graph=trace.frozenSchema;assert.ok(graph);assert.equal(graph.sha256,trace.spec.projectSnapshot.schemaSnapshot.hash);assert.ok(trace.artifacts.includes(graph.source));
  const graphBytes=await fixture.store.readArtifact(graph.source),different=Buffer.from('replaced compiled schema graph');
  const directory=path.join(root,'local-export');await fixture.service.call('report.export',{id:fixture.report.id,directory});assert.equal((await verifyReportExport(directory)).verified,true);
  const original=JSON.parse(await readFile(path.join(directory,'manifest.json'),'utf8')),entry=original.artifacts.find((artifact:any)=>artifact.source===graph.source);assert.ok(entry);
  await writeFile(path.join(directory,entry.file),different);await writeFile(path.join(directory,'manifest.json'),JSON.stringify({...original,artifacts:original.artifacts.map((artifact:any)=>artifact.source===graph.source?{...artifact,sha256:hash(different),size:different.length}:artifact)}));
  await assert.rejects(verifyReportExport(directory),/recorded evidence hash/);
  await writeFile(path.join(directory,entry.file),graphBytes);
  const missing=structuredClone(trace);delete missing.frozenSchema;const missingBytes=JSON.stringify(missing);await writeFile(path.join(directory,'trace.json'),missingBytes);await writeFile(path.join(directory,'manifest.json'),JSON.stringify({...original,documents:original.documents.map((document:any)=>document.file==='trace.json'?{...document,sha256:hash(missingBytes)}:document)}));
  await assert.rejects(verifyReportExport(directory),/no frozen network schema identity/);
  const delivery=new Map<string,Buffer>();for(const source of trace.artifacts)delivery.set(source,await fixture.store.readArtifact(source));
  const connection=(selectedTrace:any):WorkspaceConnection=>({mode:'remote',url:'http://fixture',launchUrl:'http://fixture',close:async()=>{},call:async<T>(method:string)=>method==='report.trace'?selectedTrace as T:[...delivery].map(([source,bytes])=>({path:source,size:bytes.length,sha256:hash(bytes)})) as T,artifact:async(source:string)=>delivery.get(source)!});
  const remote=path.join(root,'remote-export');await exportRemoteReport(connection(trace),fixture.report.id,remote);assert.equal((await verifyReportExport(remote)).verified,true);
  delivery.set(graph.source,different);await assert.rejects(exportRemoteReport(connection(trace),fixture.report.id,path.join(root,'remote-swapped-copy')),/recorded evidence hash/);
  await assert.rejects(exportRemoteReport(connection(missing),fixture.report.id,path.join(root,'remote-missing-graph')),/no frozen network schema identity/);
  const wrongIdentity={...trace,frozenSchema:{...graph,sha256:'0'.repeat(64)}};await assert.rejects(exportRemoteReport(connection(wrongIdentity),fixture.report.id,path.join(root,'remote-wrong-identity')),/pinned compiled graph/);
  const missingArtifact={...trace,artifacts:trace.artifacts.filter((source:string)=>source!==graph.source)};await assert.rejects(exportRemoteReport(connection(missingArtifact),fixture.report.id,path.join(root,'remote-missing-artifact')),/schema artifact is missing/);
  const ownedArtifact=fixture.store.ownedArtifact.bind(fixture.store);let graphReads=0;
  fixture.store.ownedArtifact=async(relative:string)=>{const owned=await ownedArtifact(relative);if(relative===graph.source&&++graphReads===2)await writeFile(owned.path,different);return owned;};
  try{await assert.rejects(fixture.service.call('report.export',{id:fixture.report.id,directory:path.join(root,'local-copy-race')}),/recorded evidence hash/);assert.equal(graphReads,2);}
  finally{fixture.store.ownedArtifact=ownedArtifact;await writeFile(fixture.store.file(graph.source),graphBytes);}
 }finally{await fixture?.close();await rm(root,{recursive:true,force:true});}
});

await test('CLI Inspector surfaces cleanup failures and retains both primary and cleanup errors without retrying close',async()=>{
 const root=await temporary(),name='VILOX_PRODUCT_INTEGRITY_TOKEN',previous=process.env[name],nativeLog=console.log;
 let commandFailed=false,closeCount=0;
 const server=http.createServer(async(request,response)=>{
  const chunks:Buffer[]=[];for await(const chunk of request)chunks.push(Buffer.from(chunk));const input=JSON.parse(Buffer.concat(chunks).toString('utf8'));
  const closing=input.method==='inspector.close';if(closing)closeCount++;
  response.writeHead(closing||input.method==='inspector.act'&&commandFailed?400:200,{'Content-Type':'application/json'});
  response.end(JSON.stringify(input.method==='service.info'?{product:{name:'Vilox',apiVersion:1},buildId:'a'.repeat(64)}:input.method==='inspector.start'?{sessionId:'debug_integrity',observation:{id:'observation'},candidates:[]}:closing?{error:'Cleanup failed; lease retained',code:'RECOVERY_REQUIRED'}:commandFailed?{error:'Primary command failed',code:'ACTION_REJECTED'}:{}));
 });
 try{
  process.env[name]='x'.repeat(32);console.log=()=>{};await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));
  const options=['--host',`http://127.0.0.1:${(server.address() as any).port}`,'--token-env',name,'--device','fixture','--app-id','dev.vilox.demo'];
  await assert.rejects(main(['inspect',...options]),/Cleanup failed; lease retained/);assert.equal(closeCount,1);
  commandFailed=true;const commands=path.join(root,'commands.json');await writeFile(commands,JSON.stringify([{type:'back'}]));
  await assert.rejects(main(['codegen','--file',commands,...options]),(error:any)=>error instanceof AggregateError&&error.errors.length===2&&/Primary command failed/.test(error.message)&&/Cleanup failed/.test(error.message));assert.equal(closeCount,2);
  commandFailed=false;await writeFile(commands,'[]');await assert.rejects(main(['codegen','--file',commands,...options]),/Cleanup failed/);assert.equal(closeCount,3,'An explicit close failure must not automatically retry cleanup');
 }finally{console.log=nativeLog;if(previous===undefined)delete process.env[name];else process.env[name]=previous;await new Promise<void>(resolve=>server.close(()=>resolve()));await rm(root,{recursive:true,force:true});}
});

await test('Host shutdown drains admitted work before closing stalled pre-dispatch uploads and releasing its lease',async()=>{
 const root=await temporary();let owner:Awaited<ReturnType<typeof startServer>>|undefined,upload:ReturnType<typeof httpRequest>|undefined,finish!:()=>void;
 try{
  owner=await startServer(root);let entered!:()=>void;const admitted=new Promise<void>(resolve=>{entered=resolve;}),pending=new Promise<void>(resolve=>{finish=resolve;});
  const call=owner.service.call.bind(owner.service),close=owner.service.close.bind(owner.service);
  owner.service.call=async<T>(method:string,input?:unknown)=>{if(method!=='integrity.admitted')return call<T>(method,input);entered();await pending;return{settled:true} as T;};
  owner.service.close=async()=>{await pending;await close();};
  const response=fetch(owner.url+'/api/call',{method:'POST',headers:{Authorization:`Bearer ${owner.token}`,'Content-Type':'application/json'},body:JSON.stringify({method:'integrity.admitted'})}).then(value=>value.json());await admitted;
  upload=httpRequest(owner.url+'/api/call',{method:'POST',headers:{Authorization:`Bearer ${owner.token}`,'Content-Type':'application/json','Content-Length':1000}});upload.on('error',()=>{});upload.write('{');
  await new Promise(resolve=>setTimeout(resolve,30));let closed=false;const closing=owner.close().then(()=>{closed=true;});await new Promise(resolve=>setTimeout(resolve,30));assert.equal(closed,false);assert.equal(upload.destroyed,false,'Pre-dispatch transport must remain until admitted native work drains');
  finish();let timer:ReturnType<typeof setTimeout>|undefined;try{await Promise.race([closing,new Promise((_,reject)=>{timer=setTimeout(()=>reject(Error('Server shutdown remained blocked by an unadmitted body')),2500);})]);}finally{clearTimeout(timer);}assert.equal(closed,true);assert.deepEqual(await response,{settled:true});
  await assert.rejects(readFile(path.join(root,'runtime/owner.json')),{code:'ENOENT'});owner=undefined;
 }finally{finish?.();upload?.destroy();await owner?.close();await rm(root,{recursive:true,force:true});}
});
