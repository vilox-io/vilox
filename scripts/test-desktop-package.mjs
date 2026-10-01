import {createHash} from 'node:crypto';
import {access,lstat,mkdir,mkdtemp,readdir,readFile,rm,writeFile} from 'node:fs/promises';
import {execFile as execFileCallback} from 'node:child_process';
import {promisify} from 'node:util';
import os from 'node:os';
import path from 'node:path';
import {fileURLToPath,pathToFileURL} from 'node:url';
import {createRequire} from 'node:module';
import * as asar from '@electron/asar';

const execFile=promisify(execFileCallback);
const root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const output=path.resolve(root,'release/desktop');
const reportPath=process.env.VELA_DESKTOP_PACKAGE_REPORT?path.resolve(process.env.VELA_DESKTOP_PACKAGE_REPORT):path.join(output,'desktop-package-acceptance.json');
const publicEntryPoints=['@vela/device','@vela/device/client','@vela/device/protocol','@vela/device/selectors','@vela/device/integration','@vela/device/cli','@vela/wright','@vela/wright/cli','@vela/wright/test','@vela/wright/strategy'];
const hash=bytes=>createHash('sha256').update(bytes).digest('hex');
const report={schema:1,startedAt:new Date().toISOString(),status:'running',artifact:null,checks:[],limitations:[]};
const check=(name,details={})=>report.checks.push({name,status:'passed',...details});
function fail(message){throw new Error(message);}
function safePath(value,label){
  if(typeof value!=='string'||!value||value.startsWith('/')||value.includes('\\')||/[\0\r\n]/.test(value)||value.split('/').some(part=>!part||part==='.'||part==='..'||part.startsWith('.')))fail(`unsafe ${label}: ${JSON.stringify(value)}`);
  if(forbidden(value))fail(`physical-device product or signing material found in ${label}: ${value}`);
}
function forbidden(value){
  return /(^|\/)(physical|debug-iphoneos|iphoneos)(\/|$)/i.test(value)
    || /(^|\/)[^/]*\.(mobileprovision|provisionprofile|p12|p8|pfx|key|pem|cer|crt|csr)$/i.test(value);
}
async function walk(directory,label){
  const info=await lstat(directory);
  if(info.isSymbolicLink()||!info.isDirectory())fail(`${label} is not a regular directory: ${directory}`);
  const files=[];
  async function visit(current,relative=''){
    for(const entry of await readdir(current,{withFileTypes:true})){
      const name=relative?`${relative}/${entry.name}`:entry.name;
      safePath(name,`${label} inventory path`);
      const full=path.join(current,entry.name),child=await lstat(full);
      if(child.isSymbolicLink())fail(`${label} contains a symlink: ${name}`);
      if(child.isDirectory())await visit(full,name);
      else if(child.isFile()){
        const bytes=await readFile(full);
        files.push({path:name,bytes:bytes.length,sha256:hash(bytes)});
      }else fail(`${label} contains a non-file entry: ${name}`);
    }
  }
  await visit(directory);
  return files.sort((a,b)=>a.path.localeCompare(b.path));
}
function compareInventory(actual,expected,label){
  const paths=value=>value.map(item=>item.path).sort((a,b)=>a.localeCompare(b));
  if(JSON.stringify(paths(actual))!==JSON.stringify(paths(expected)))fail(`${label} paths do not match the allowlisted inventory`);
  const byPath=new Map(actual.map(item=>[item.path,item]));
  for(const item of expected){
    const got=byPath.get(item.path);
    if(!got||got.bytes!==item.bytes||got.sha256!==item.sha256)fail(`${label} size/hash mismatch for ${item.path}`);
  }
}
async function findApps(base,depth=0){
  if(depth>4)return[];
  let entries;
  try{entries=await readdir(base,{withFileTypes:true});}catch(error){if(error.code==='ENOENT')return[];throw error;}
  const found=[];
  for(const entry of entries){
    if(!entry.isDirectory()||entry.isSymbolicLink())continue;
    const full=path.join(base,entry.name);
    if(entry.name.endsWith('.app'))found.push(full);
    else if(depth<4)found.push(...await findApps(full,depth+1));
  }
  return found;
}
async function binaryArchitectures(file){
  const {stdout}=await execFile('/usr/bin/lipo',['-archs',file],{timeout:15000,maxBuffer:1024*1024});
  return stdout.trim().split(/\s+/).filter(Boolean).sort();
}
function normalizeArchivePath(value){return value.replace(/^\/+|^\.\//,'').replaceAll('\\','/');}

async function main(){
  const {stdout:stageOut,stderr:stageErr}=await execFile(process.execPath,['scripts/stage-device-assets.mjs'],{cwd:root,timeout:120000,maxBuffer:8*1024*1024});
  check('source-staging-and-provenance',{summary:stageOut.trim(),stderr:stageErr.trim()||undefined});

  const assetsRoot=path.join(root,'packages/device/assets');
  const sourceFiles=await walk(assetsRoot,'source staged native assets');
  const inventory=JSON.parse((await readFile(path.join(assetsRoot,'inventory.json'),'utf8')));
  if(inventory.schema!==1||inventory.kind!=='vela-native-assets'||!Array.isArray(inventory.files))fail('source native asset inventory has an unsupported schema');
  compareInventory(sourceFiles.filter(item=>item.path!=='inventory.json'),inventory.files,'source native asset inventory');
  const expectedResourceFiles=[...inventory.files,{path:'inventory.json',bytes:(await readFile(path.join(assetsRoot,'inventory.json'))).length,sha256:hash(await readFile(path.join(assetsRoot,'inventory.json')))}].sort((a,b)=>a.path.localeCompare(b.path));
  const expectedNotices=['ARTEMIS-LICENSE','ARTEMIS-PROVENANCE.md','WDA-LICENSE','WDA-PATCHES.md'].map(name=>`notices/${name}`);
  for(const notice of expectedNotices)if(!inventory.files.some(item=>item.path===notice))fail(`required upstream notice is absent: ${notice}`);
  check('source-allowlist-inventory',{files:inventory.files.length,notices:expectedNotices.length});

  const supplied=process.argv[2]&&path.resolve(process.argv[2]);
  const apps=supplied?[supplied]:await findApps(output);
  if(apps.length!==1)fail(`expected exactly one packaged .app under ${output}; found ${apps.length}${apps.length?`: ${apps.join(', ')}`:''}`);
  const app=apps[0];
  if(!app.endsWith('.app'))fail(`artifact is not a .app bundle: ${app}`);
  const appStat=await lstat(app);
  if(appStat.isSymbolicLink()||!appStat.isDirectory())fail('packaged .app is not a regular directory');
  const resources=path.join(app,'Contents/Resources');
  const appAsar=path.join(resources,'app.asar');
  const nativeRoot=path.join(resources,'native-assets');
  const networkBinary=path.join(resources,'bin/mtest-network');
  await access(appAsar);await access(networkBinary);
  report.artifact={path:path.relative(root,app),appAsar:path.relative(root,appAsar),nativeAssets:path.relative(root,nativeRoot),networkBinary:path.relative(root,networkBinary)};

  const executableName=path.basename(app,'.app');
  const executable=path.join(app,'Contents/MacOS',executableName);
  await access(executable);
  const appArchitectures=await binaryArchitectures(executable);
  if(!appArchitectures.includes('arm64'))fail(`packaged app is not arm64: ${appArchitectures.join(', ')}`);
  if(appArchitectures.some(arch=>arch!=='arm64'))fail(`arm64 dir artifact unexpectedly contains a non-arm64 app executable: ${appArchitectures.join(', ')}`);
  const networkArchitectures=await binaryArchitectures(networkBinary);
  if(!networkArchitectures.includes('arm64'))fail(`packaged Go network worker is not arm64: ${networkArchitectures.join(', ')}`);
  check('macos-arm64-dir-artifact',{appArchitectures,networkArchitectures});

  const packagedFiles=await walk(nativeRoot,'packaged native assets');
  compareInventory(packagedFiles,expectedResourceFiles,'packaged native assets');
  const apk=packagedFiles.find(item=>item.path==='mtest-helper.apk');
  const android=JSON.parse(await readFile(path.join(nativeRoot,'mtest-helper.json'),'utf8'));
  if(!apk||apk.bytes!==android.bytes||apk.sha256!==android.sha256)fail('packaged Android helper APK does not match its provenance metadata');
  const wdaManifest=JSON.parse(await readFile(path.join(nativeRoot,'ios-wda/simulator/manifest.json'),'utf8'));
  const xctestrun=`ios-wda/simulator/Products/${wdaManifest.xctestrun}`;
  if(wdaManifest.kind!=='simulator'||!packagedFiles.some(item=>item.path===xctestrun))fail('packaged simulator WDA xctestrun/metadata is missing');
  const wdaRunner=path.join(nativeRoot,'ios-wda/simulator/Products/Debug-iphonesimulator/WebDriverAgentRunner-Runner.app/WebDriverAgentRunner-Runner');
  const wdaArchitectures=await binaryArchitectures(wdaRunner);
  if(!wdaArchitectures.includes('arm64'))fail(`simulator WDA runner has no arm64 slice: ${wdaArchitectures.join(', ')}`);
  if(packagedFiles.some(item=>item.path.startsWith('ios-helper/')))fail('retired iOS simulator helper is still packaged');
  if(packagedFiles.some(item=>item.path.startsWith('harmony-runner/')))fail('experimental Harmony HAP is packaged');
  const filesManifest=JSON.parse(await readFile(path.join(nativeRoot,'app-files/manifest.json'),'utf8'));
  if(filesManifest.protocol!==1||filesManifest.gateProtocol!==1||filesManifest.kind!=='vela-app-files')fail('packaged App files manifest/gate protocol is missing');
  for(const key of ['darwin-arm64','linux-arm64','linux-amd64']){
    const target=filesManifest.targets?.[key],actual=packagedFiles.find(item=>item.path==='app-files/'+key+'/vela-app-files');
    if(!target||target.file!==key+'/vela-app-files'||!actual||target.bytes!==actual.bytes||target.sha256!==actual.sha256)fail('packaged App files target/hash does not match manifest: '+key);
  }
  check('packaged-native-inventory-and-provenance',{files:packagedFiles.length,androidApkSha256:android.sha256,wdaXctestrun:xctestrun,wdaArchitectures});

  const archivePaths=asar.listPackage(appAsar).map(normalizeArchivePath);
  if(archivePaths.some(name=>/^node_modules\/@vela\/device\/dist\/harmony-runner\./.test(name)))fail('experimental Harmony TestKit bridge is in the product archive');
  if(archivePaths.some(name=>/^node_modules\/@vela\/device\/(experimental-dist|src)(\/|$)/.test(name)))fail('Vela device source or experiment build is in the product archive');
  const requiredArchiveFiles=['package.json','electron/main.cjs','dist/network.js','dist/store.js','node_modules/@vela/device/package.json','node_modules/@vela/wright/package.json'];
  for(const required of requiredArchiveFiles)if(!archivePaths.includes(required))fail(`app.asar is missing ${required}`);
  const packagedPublicEntryPoints=[];
  for(const [name,file] of [['@vela/device','node_modules/@vela/device/package.json'],['@vela/wright','node_modules/@vela/wright/package.json']]){
    const manifest=JSON.parse(asar.extractFile(appAsar,file).toString('utf8'));
    if(!manifest.exports||typeof manifest.exports!=='object'||Array.isArray(manifest.exports))fail(`packaged ${name} manifest has no public exports`);
    for(const subpath of Object.keys(manifest.exports)){
      if(subpath==='.')packagedPublicEntryPoints.push(name);
      else if(subpath.startsWith('./'))packagedPublicEntryPoints.push(`${name}/${subpath.slice(2)}`);
      else fail(`packaged ${name} manifest has an invalid public export key: ${subpath}`);
    }
  }
  if(JSON.stringify(packagedPublicEntryPoints.sort())!==JSON.stringify([...publicEntryPoints].sort()))fail(`packaged public export list differs from acceptance coverage: ${packagedPublicEntryPoints.join(', ')}`);
  if(archivePaths.some(name=>/^node_modules\/@vela\/device\/assets(?:\/|$)/.test(name)))fail('@vela/device native assets were duplicated inside app.asar instead of using the shared external root');
  for(const name of archivePaths)if(forbidden(name))fail(`physical-device product or signing material is in app.asar: ${name}`);
  const packagedMain=asar.extractFile(appAsar,'electron/main.cjs').toString('utf8');
  if(!packagedMain.includes("path.join(process.resourcesPath,'native-assets')")||!packagedMain.includes("path.join(__dirname,'../packages/device/assets')")||!packagedMain.includes('process.env.VELA_DEVICE_ASSETS??=')||!packagedMain.includes("process.env.MTEST_HELPER_APK=path.join(process.env.VELA_DEVICE_ASSETS,'mtest-helper.apk')")||!packagedMain.includes("path.join(process.resourcesPath,'bin','mtest-network')"))fail('packaged Electron main does not use the canonical native-assets root and separate Go worker path');
  if(packagedMain.includes('MTEST_IOS_HELPER_PRODUCTS='))fail('packaged Electron main overrides the canonical iOS-helper asset root');
  const asarBytes=await readFile(appAsar);
  check('app-asar-layout',{entries:archivePaths.length,sha256:hash(asarBytes),requiredModules:publicEntryPoints,publicExportsMatchPackageManifests:true,nativeAssetsOutsideAsar:true,canonicalMainPath:true});

  const resourcesFiles=await walk(resources,'packaged app resources');
  for(const item of resourcesFiles)if(forbidden(item.path))fail(`physical-device product or signing material is in app resources: ${item.path}`);
  if(resourcesFiles.some(item=>item.path.startsWith('bin/ios-helper/Products/')))fail('physical-device/helper products were copied to Resources/bin');
  if(resourcesFiles.some(item=>item.path.startsWith('native-assets/ios-wda/physical/')))fail('physical WDA products are packaged');
  check('physical-products-and-signing-material-excluded',{resourcesFiles:resourcesFiles.length,checkedAsarEntries:archivePaths.length});

  const temporary=await mkdtemp(path.join(os.tmpdir(),'vela-desktop-package-test-'));
  try{
    const home=path.join(temporary,'vela-home');
    const runner=path.join(temporary,'packaged-runtime-check.mjs');
const runnerSource=`import path from 'node:path';
import {createRequire} from 'node:module';
import {pathToFileURL} from 'node:url';
import {assertRejectedTLS} from ${JSON.stringify(pathToFileURL(path.join(root,'scripts/fixtures/packaged-tls-diagnostics.mjs')).href)};
const appAsar=process.env.VELA_ACCEPTANCE_ASAR;
const require=createRequire(path.join(appAsar,'dist/server.js'));
const publicEntryPoints=${JSON.stringify(publicEntryPoints)};
const modules={};
for(const specifier of publicEntryPoints){
  const file=require.resolve(specifier);
  if(!file.startsWith(appAsar+path.sep))throw new Error(specifier+' resolved outside app.asar: '+file);
  await import(pathToFileURL(file).href);
  modules[specifier]=file;
}
const {DeviceSessionClient,AppFileRequest,AppFilePreparation}=await import(pathToFileURL(require.resolve('@vela/device')).href);
if(typeof DeviceSessionClient.prototype.files!=='function'||typeof DeviceSessionClient.prototype.prepareFiles!=='function'||typeof DeviceSessionClient.prototype.releaseFiles!=='function')throw Error('packaged file SDK lifecycle is missing');
if(!AppFileRequest.safeParse({operation:'read',path:'cache/fixture.bin'}).success||AppFileRequest.safeParse({operation:'read',path:'../outside'}).success)throw Error('packaged file request contract is invalid');
if(AppFilePreparation.safeParse({source:'harmony-debug-bundle'}).success)throw Error('packaged Harmony preparation accepted incomplete identity/scope');
const {NetworkWorker}=await import(pathToFileURL(path.join(appAsar,'dist/network.js')).href);
const {Store}=await import(pathToFileURL(path.join(appAsar,'dist/store.js')).href);
const {readInterceptionFailures}=await import(pathToFileURL(path.join(appAsar,'dist/traffic.js')).href);
const store=new Store(process.env.VELA_HOME);await store.init();
const runId='package-tls-fixture';await store.put('runs',runId,{id:runId,status:'cancelled'});
const worker=new NetworkWorker(store,runId,{binary:process.env.MTEST_NETWORK_BINARY,upstreamEnv:async()=>({HTTP_PROXY:'',HTTPS_PROXY:'',ALL_PROXY:'',http_proxy:'',https_proxy:'',all_proxy:'',NO_PROXY:'*',no_proxy:'*'})});
let health,flowSnapshot,stopped=false;
try{
  const ready=await worker.start();
  health=await worker.call('/health');
  if(health?.ready!==true)throw new Error('network health endpoint did not return ready=true');
  flowSnapshot=await worker.flows();
  if(flowSnapshot?.flows!==null&&!Array.isArray(flowSnapshot?.flows))throw new Error('network /flows did not return a flow list');
  const flowCount=flowSnapshot.flows?.length??0;
  await worker.call('/activate',{id:'package-tls-failure',rules:[]});
  const tlsDiagnostic=await assertRejectedTLS(worker,ready,()=>readInterceptionFailures(store,runId));
  await worker.stop();stopped=worker.info===undefined;
  if(!stopped)throw new Error('NetworkWorker did not report stopped after stop() resolved');
  let rejected=false;try{await worker.flows();}catch(error){rejected=String(error).includes('not started');}
  if(!rejected)throw new Error('NetworkWorker accepted a request after shutdown');
  process.stdout.write(JSON.stringify({modules,ready,health,flowCount,stopped,tlsDiagnostic})+'\\n');
}catch(error){try{await worker.stop();}catch(cleanup){throw new AggregateError([error,cleanup],'Packaged runtime check failed and worker cleanup is unconfirmed');}throw error;}
`;
    await writeFile(runner,runnerSource,{flag:'wx',mode:0o600});
    const electron=path.join(app,'Contents/MacOS',executableName);
    const env={...process.env,ELECTRON_RUN_AS_NODE:'1',VELA_ACCEPTANCE_ASAR:appAsar,VELA_HOME:home,MTEST_NETWORK_BINARY:networkBinary,VELA_DEVICE_ASSETS:nativeRoot};
    const {stdout:help,stderr:helpError}=await execFile(electron,[path.join(appAsar,'dist/cli.js'),'--home',home,'help'],{cwd:temporary,env,timeout:30000,maxBuffer:1024*1024});
    if(!help.includes('vela call OPERATION')||!help.includes('vela mcp'))fail('packaged workbench CLI did not load its actual command/service dependency graph');
    check('packaged-workbench-cli-startup',{entry:'dist/cli.js',stderr:helpError.trim()||undefined,velaHomeWasTemporary:true});
    const {stdout,stderr}=await execFile(electron,[runner],{cwd:temporary,env,timeout:120000,maxBuffer:8*1024*1024});
    let runtime;
    try{runtime=JSON.parse(stdout.trim());}catch{fail(`packaged Electron runtime check did not emit valid JSON; stdout=${stdout.slice(0,2000)} stderr=${stderr.slice(0,2000)}`);}
    if(runtime.stopped!==true||runtime.health?.ready!==true||runtime.flowCount!==0)fail('packaged Go network worker did not pass local health/start/respond/stop checks');
    if(!Object.values(runtime.modules??{}).every(value=>value.startsWith(appAsar+path.sep)))fail('packaged module resolution escaped app.asar');
    check('packaged-module-resolution-and-go-worker',{modules:runtime.modules,health:runtime.health,flowCount:runtime.flowCount,stopped:runtime.stopped,stderr:stderr.trim()||undefined,velaHomeWasTemporary:true,networkCalls:'localhost only'});
    if(runtime.tlsDiagnostic?.attribution!=='failure_time_only'||runtime.tlsDiagnostic?.archiveMatches!==true||runtime.tlsDiagnostic?.httpFlows!==0)fail('packaged TLS rejection contract or archive readback failed');
    check('packaged-tls-rejection-contract',{...runtime.tlsDiagnostic,networkCalls:'owned loopback proxy only; no upstream HTTP request',trustChanges:'none; isolated empty client trust store'});
  }finally{await rm(temporary,{recursive:true,force:true});}

  report.limitations.push('No physical device, Android emulator, or iOS simulator was used; the report validates packaged inventory/provenance, local worker health and the isolated TLS diagnostic/archive contract, not device-runtime or Bilibili business acceptance.');
  report.limitations.push('The dir artifact is unsigned and was not notarized or deployed.');
  report.status='passed';
  report.finishedAt=new Date().toISOString();
  await writeFile(reportPath,JSON.stringify(report,null,2)+'\n');
  console.log(JSON.stringify({report:reportPath,status:report.status,checks:report.checks.length,artifact:report.artifact},null,2));
}

try{await mkdir(path.dirname(reportPath),{recursive:true});await main();}
catch(error){
  report.status='failed';report.finishedAt=new Date().toISOString();report.failure=String(error?.stack??error);
  try{await writeFile(reportPath,JSON.stringify(report,null,2)+'\n');}catch{}
  console.error(JSON.stringify({report:reportPath,status:report.status,failure:report.failure},null,2));
  process.exitCode=1;
}
