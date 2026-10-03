import {createHash,randomUUID} from 'node:crypto';
import fs from 'node:fs';
import {copyFile,cp,lstat,mkdir,mkdtemp,readFile,readdir,rm,writeFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {execFile as execFileCallback} from 'node:child_process';
import {promisify} from 'node:util';

const root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const execFile=promisify(execFileCallback);
const packageDir=path.join(root,'packages/device');
const source=path.join(root,'bin');
const target=path.join(packageDir,'assets');
if(process.env.VELA_INCLUDE_HARMONY_TESTKIT!==undefined)
  throw Error('Harmony TestKit HAP is not a product asset; remove VELA_INCLUDE_HARMONY_TESTKIT');
const outputs=['ios-wda','app-files','vela-helper.apk','vela-helper.json','notices','inventory.json'];
// Exact retired first-party outputs are removed during the Vela naming migration.
const retiredOutputs=['ios-helper','harmony','harmony-runner','mtest-helper.apk','mtest-helper.json'];
const notices=[
  ['third_party/artemis/LICENSE','ARTEMIS-LICENSE'],
  ['agents/android/PROVENANCE.md','ARTEMIS-PROVENANCE.md'],
  ['vendor/WebDriverAgent/LICENSE','WDA-LICENSE'],
  ['vendor/WebDriverAgent/VELA_PATCHES.md','WDA-PATCHES.md'],
];
const digest=bytes=>createHash('sha256').update(bytes).digest('hex');
const fail=message=>{throw new Error(`Native asset staging: ${message}`);};
const isPlainObject=value=>value!==null&&typeof value==='object'&&!Array.isArray(value);

function safeRelative(value,label='path'){
  if(typeof value!=='string'||!value||value.startsWith('/')||value.includes('\\')||/[\0\r\n]/.test(value))fail(`unsafe ${label}: ${JSON.stringify(value)}`);
  const parts=value.split('/');
  if(parts.some(part=>!part||part==='.'||part==='..'||part.startsWith('.')))fail(`unsafe ${label}: ${JSON.stringify(value)}`);
  if(isForbidden(value))fail(`excluded native build/signing product found at ${value}`);
  return value;
}
function isForbidden(value){
  const lower=value.toLowerCase();
  return /(^|\/)(physical|debug-iphoneos|iphoneos)(\/|$)/.test(lower)
    || /(^|\/)(signing\.xcconfig|.*\.(mobileprovision|provisionprofile|p12|p8|pfx|key|pem|cer|crt|csr|xcuserstate))$/i.test(value)
    || /(^|\/)(deriveddata|intermediates\.noindex|index\.noindex|sourcepackages|dsyms?)(\/|$)/i.test(value);
}
async function fileInfo(file,label){
  const info=await lstat(file);
  if(info.isSymbolicLink()||!info.isFile())fail(`${label} must be a regular non-symlink file: ${file}`);
  const bytes=await readFile(file);
  return{bytes:bytes.length,sha256:digest(bytes),data:bytes};
}
async function jsonFile(file,label){
  const item=await fileInfo(file,label);
  try{return JSON.parse(item.data.toString('utf8'));}
  catch(error){fail(`${label} is not valid JSON (${error.message})`);}
}
async function plistFile(file,label){
  await fileInfo(file,label);
  let stdout;
  try{({stdout}=await execFile('plutil',['-convert','json','-o','-',file],{timeout:15000,maxBuffer:4*1024*1024}));}
  catch(error){fail(`${label} is not a valid property list (${error.message})`);}
  let value;
  try{value=JSON.parse(stdout);}
  catch(error){fail(`${label} did not decode as a property-list dictionary (${error.message})`);}
  if(!isPlainObject(value))fail(`${label} must contain a property-list dictionary`);
  return value;
}
async function bundleExecutable(bundle,label,kind='bundle'){
  const info=await plistFile(path.join(bundle,'Info.plist'),`${label} Info.plist`);
  const name=info.CFBundleExecutable;
  if(typeof name!=='string'||!name||name==='.'||name==='..'||name.includes('/')||name.includes('\\'))fail(`${label} Info.plist has an invalid CFBundleExecutable`);
  const candidates=kind==='framework'?[path.join(bundle,name),path.join(bundle,'Versions/A',name)]:[path.join(bundle,name)];
  let executable;
  for(const candidate of candidates){try{const item=await fileInfo(candidate,`${label} executable`);executable={candidate,data:item.data};break;}catch(error){if(!String(error.message).includes('ENOENT'))throw error;}}
  if(!executable)fail(`${label} executable named by Info.plist is missing: ${name}`);
  const magic=executable.data.subarray(0,4).toString('hex');
  if(!['feedface','cefaedfe','feedfacf','cffaedfe','cafebabe','bebafeca','cafebabf','bfbafeca'].includes(magic))fail(`${label} executable named by Info.plist is not a Mach-O binary: ${name}`);
  return{info,executable:executable.candidate};
}
function resolveXctestrunReference(value,productsRoot,hostRelative,label){
  if(typeof value!=='string')fail(`${label} must be a string`);
  let relative;
  if(value.startsWith('__TESTROOT__/'))relative=value.slice('__TESTROOT__/'.length);
  else if(value.startsWith('__TESTHOST__/'))relative=path.posix.join(hostRelative,value.slice('__TESTHOST__/'.length));
  else fail(`${label} has an unsupported xctestrun target reference: ${value}`);
  safeRelative(relative,label);
  return path.resolve(productsRoot,...relative.split('/'));
}
async function validateXctestrun(file,productsRoot,{targetName,hostRelative,testBundleRelative,dependentRelative,uiTargetRelative,label}){
  const run=await plistFile(file,`${label} xctestrun`);
  const target=run[targetName];
  if(!isPlainObject(target))fail(`${label} xctestrun is missing target configuration ${targetName}`);
  if(target.BlueprintName!==targetName||target.IsUITestBundle!==true||target.IsXCTRunnerHostedTestBundle!==true)fail(`${label} xctestrun target ${targetName} is not a hosted UI-test target`);
  const hostPath=resolveXctestrunReference(target.TestHostPath,productsRoot,hostRelative,`${label} TestHostPath`);
  const testBundlePath=resolveXctestrunReference(target.TestBundlePath,productsRoot,hostRelative,`${label} TestBundlePath`);
  if(hostPath!==path.resolve(productsRoot,...hostRelative.split('/')))fail(`${label} xctestrun target references the wrong test host`);
  if(testBundlePath!==path.resolve(productsRoot,...testBundleRelative.split('/')))fail(`${label} xctestrun target references the wrong test bundle`);
  const dependencies=target.DependentProductPaths;
  if(!Array.isArray(dependencies)||!dependencies.length)fail(`${label} xctestrun target has no dependent product references`);
  const resolved=[];
  for(const [index,dependency] of dependencies.entries()){
    const full=resolveXctestrunReference(dependency,productsRoot,hostRelative,`${label} dependent product ${index}`);
    try{const info=await lstat(full);if(info.isSymbolicLink()||(!info.isFile()&&!info.isDirectory()))fail(`${label} xctestrun dependent product is not a regular product: ${dependency}`);}
    catch(error){if(error.code==='ENOENT')fail(`${label} xctestrun references a missing dependent product: ${dependency}`);throw error;}
    resolved.push(full);
  }
  for(const relative of dependentRelative){
    const full=path.resolve(productsRoot,...relative.split('/'));
    if(!resolved.includes(full))fail(`${label} xctestrun target does not reference required product ${relative}`);
  }
  if(uiTargetRelative){
    const uiPath=resolveXctestrunReference(target.UITargetAppPath,productsRoot,hostRelative,`${label} UITargetAppPath`);
    if(uiPath!==path.resolve(productsRoot,...uiTargetRelative.split('/')))fail(`${label} xctestrun target references the wrong UI target app`);
  }
  return target;
}
async function tree(directory,label){
  const rootStat=await lstat(directory);
  if(rootStat.isSymbolicLink()||!rootStat.isDirectory())fail(`${label} must be a real directory: ${directory}`);
  const files=[],directories=[];
  async function walk(current,relative=''){
    for(const entry of await readdir(current,{withFileTypes:true})){
      const child=relative?`${relative}/${entry.name}`:entry.name;
      safeRelative(child,`${label} inventory path`);
      const full=path.join(current,entry.name),info=await lstat(full);
      if(info.isSymbolicLink())fail(`${label} contains a symbolic link: ${child}`);
      if(info.isDirectory()){
        directories.push(child);
        await walk(full,child);
      }else if(info.isFile()){
        const bytes=await readFile(full);
        files.push({path:child,bytes:bytes.length,sha256:digest(bytes)});
      }else fail(`${label} contains a non-file inventory entry: ${child}`);
    }
  }
  await walk(directory);
  files.sort((a,b)=>a.path.localeCompare(b.path));
  directories.sort((a,b)=>a.localeCompare(b));
  return{files,directories};
}
async function sourcePath(relative,label){
  safeRelative(relative,`${label} source path`);
  const full=path.resolve(root,...relative.split('/'));
  if(!full.startsWith(root+path.sep))fail(`${label} source path escapes repository: ${relative}`);
  let current=root;
  for(const part of relative.split('/')){
    current=path.join(current,part);
    const info=await lstat(current);
    if(info.isSymbolicLink())fail(`${label} source path traverses a symbolic link: ${relative}`);
  }
  return full;
}
async function checkSourceFiles(sourceFiles,label){
  if(!isPlainObject(sourceFiles)||!Object.keys(sourceFiles).length)fail(`${label} manifest has no source provenance`);
  for(const [relative,expected] of Object.entries(sourceFiles)){
    if(!/^[a-f0-9]{64}$/.test(expected))fail(`${label} manifest has an invalid source hash for ${relative}`);
    const file=await sourcePath(relative,label),actual=await fileInfo(file,`${label} source`);
    if(actual.sha256!==expected)fail(`${label} source is stale; rebuild the artifact for ${relative}`);
  }
}
async function copyVerified(sourceFile,destination,label,expected){
  const before=await fileInfo(sourceFile,label);
  if(expected&&(before.bytes!==expected.bytes||before.sha256!==expected.sha256))fail(`${label} checksum/size mismatch`);
  await mkdir(path.dirname(destination),{recursive:true});
  await copyFile(sourceFile,destination);
  const after=await fileInfo(destination,`copied ${label}`);
  if(before.bytes!==after.bytes||before.sha256!==after.sha256)fail(`${label} changed while staging`);
  return{bytes:after.bytes,sha256:after.sha256};
}
function exactPaths(actual,expected,label){
  const left=[...actual].sort(),right=[...expected].sort();
  if(JSON.stringify(left)!==JSON.stringify(right))fail(`${label} inventory mismatch; expected ${right.join(', ')}, found ${left.join(', ')}`);
}
const assetRootStat=await (async()=>{try{return await lstat(target);}catch(error){if(error.code==='ENOENT')return undefined;throw error;}})();
if(assetRootStat){
  if(assetRootStat.isSymbolicLink()||!assetRootStat.isDirectory())fail('owned packages/device/assets output is not a regular directory');
  const existing=await readdir(target);
  for(const name of existing)if(!outputs.includes(name)&&!retiredOutputs.includes(name))fail(`refusing to remove unowned asset output ${JSON.stringify(name)}`);
  await tree(target,'existing staged assets');
}

const temporary=await mkdtemp(path.join(packageDir,'.native-assets-stage-'));
let backup;
try{
  const filesSource=path.join(source,'app-files'),filesManifestFile=path.join(filesSource,'manifest.json'),filesManifest=await jsonFile(filesManifestFile,'App files metadata');
  if(filesManifest.protocol!==1||filesManifest.gateProtocol!==1||filesManifest.mutationProtocol!==1||filesManifest.transferProtocol!==1||filesManifest.pushProtocol!==1||filesManifest.pushStreamProtocol!==1||filesManifest.pushCleanupProtocol!==1||filesManifest.protectionProtocol!==1||filesManifest.kind!=='vela-app-files'||!/^go version go1\.27\.1 \S+$/.test(filesManifest.goVersion??''))fail('App files metadata has an unsupported protocol, gate or compiler');
  const filesSources=['packages/device/native/app-files/go.mod','packages/device/native/app-files/files.go','packages/device/native/app-files/gate.go','packages/device/native/app-files/main.go','packages/device/native/app-files/mutations.go','packages/device/native/app-files/protection.go','packages/device/native/app-files/transfers.go','packages/device/native/app-files/push.go','packages/device/native/app-files/push_cleanup.go','packages/device/native/app-files/push_input_linux.go','packages/device/native/app-files/push_input_darwin.go','packages/device/native/app-files/push_commit_darwin.go','packages/device/native/app-files/push_commit_linux.go','packages/device/native/app-files/push_commit_linux_amd64.go','packages/device/native/app-files/push_commit_linux_arm64.go','scripts/build-app-files.mjs'];
  if(!isPlainObject(filesManifest.sourceFiles))fail('App files metadata has no source provenance');
  exactPaths(Object.keys(filesManifest.sourceFiles),filesSources,'App files source provenance');await checkSourceFiles(filesManifest.sourceFiles,'App files');
  const fileTargets=['darwin-arm64','linux-arm64','linux-amd64'];
  if(!isPlainObject(filesManifest.targets))fail('App files metadata has no targets');
  exactPaths(Object.keys(filesManifest.targets),fileTargets,'App files targets');
  const filesTree=await tree(filesSource,'App files source');
  exactPaths(filesTree.files.map(item=>item.path),['manifest.json',...fileTargets.map(key=>key+'/vela-app-files')],'App files source files');
  exactPaths(filesTree.directories,fileTargets,'App files source directories');
  for(const key of fileTargets){
    const target=filesManifest.targets[key],relative=key+'/vela-app-files';
    if(!isPlainObject(target)||target.file!==relative||!Number.isSafeInteger(target.bytes)||target.bytes<=0||!/^[a-f0-9]{64}$/.test(target.sha256??''))fail('App files target has an invalid path, size or hash: '+key);
    const binary=path.join(filesSource,relative),info=await fileInfo(binary,'App files '+key),bytes=info.data;
    if(!((await lstat(binary)).mode&0o111))fail('App files target is not executable: '+key);
    const valid=key==='darwin-arm64'?bytes.length>=32&&bytes.readUInt32LE(0)===0xfeedfacf&&bytes.readUInt32LE(4)===0x0100000c:
      bytes.length>=64&&bytes.subarray(0,4).toString('hex')==='7f454c46'&&bytes[4]===2&&bytes[5]===1&&bytes.readUInt16LE(18)===(key==='linux-arm64'?183:62);
    if(!valid)fail('App files binary format/ABI does not match target: '+key);
    await copyVerified(binary,path.join(temporary,'app-files',relative),'App files '+key,target);
  }
  await copyVerified(filesManifestFile,path.join(temporary,'app-files/manifest.json'),'App files metadata');
  const androidApk=path.join(source,'vela-helper.apk'),androidManifestFile=path.join(source,'vela-helper.json');
  const androidManifest=await jsonFile(androidManifestFile,'Android helper metadata');
  if(androidManifest.package!=='dev.vela.helper'||androidManifest.protocol!==1||!Number.isSafeInteger(androidManifest.bytes)||androidManifest.bytes<=0||!/^[a-f0-9]{64}$/.test(androidManifest.sha256))fail('Android helper metadata has an invalid layout or hash');
  await checkSourceFiles(androidManifest.sourceFiles,'Android helper');
  const androidExpected={bytes:androidManifest.bytes,sha256:androidManifest.sha256};
  await copyVerified(androidApk,path.join(temporary,'vela-helper.apk'),'Android helper APK',androidExpected);
  await copyVerified(androidManifestFile,path.join(temporary,'vela-helper.json'),'Android helper metadata');

  const wdaSource=path.join(source,'ios-wda/simulator');
  const wdaManifest=await jsonFile(path.join(wdaSource,'manifest.json'),'simulator WDA metadata');
  if(wdaManifest.kind!=='simulator'||wdaManifest.backend!=='vela-vendored-wda'||typeof wdaManifest.xctestrun!=='string'||!/^[-A-Za-z0-9_.]+\.xctestrun$/.test(wdaManifest.xctestrun)||!/^[a-f0-9]{40}$/i.test(wdaManifest.upstreamCommit??''))fail('simulator WDA metadata has an invalid layout or provenance');
  await checkSourceFiles(wdaManifest.sourceFiles,'simulator WDA');
  const wdaTree=await tree(wdaSource,'simulator WDA');
  for(const name of wdaTree.files.map(item=>item.path))if(name!=='manifest.json'&&name!=='Products/'+wdaManifest.xctestrun&&!name.startsWith('Products/Debug-iphonesimulator/'))fail(`unexpected simulator WDA output ${name}`);
  for(const name of wdaTree.directories)if(name!=='Products'&&name!=='Products/Debug-iphonesimulator'&&!name.startsWith('Products/Debug-iphonesimulator/'))fail(`unexpected simulator WDA directory ${name}`);
  const wdaProducts=path.join(wdaSource,'Products');
  const wdaProductsRoot=path.join(wdaProducts,'Debug-iphonesimulator');
  const wdaRunnerApp='WebDriverAgentRunner-Runner.app';
  const wdaTestBundle='WebDriverAgentRunner.xctest';
  const wdaRunnerRelative=`Debug-iphonesimulator/${wdaRunnerApp}`;
  const wdaTestBundleRelative=`${wdaRunnerRelative}/PlugIns/${wdaTestBundle}`;
  const wdaFrameworkRelative='Debug-iphonesimulator/WebDriverAgentLib.framework';
  const wdaRequired=[
    `Products/${wdaManifest.xctestrun}`,
    `Products/${wdaRunnerRelative}/Info.plist`,
    `Products/${wdaRunnerRelative}/WebDriverAgentRunner-Runner`,
    `Products/${wdaTestBundleRelative}/Info.plist`,
    `Products/${wdaTestBundleRelative}/WebDriverAgentRunner`,
    `Products/${wdaFrameworkRelative}/Info.plist`,
    `Products/${wdaFrameworkRelative}/WebDriverAgentLib`,
  ];
  for(const name of wdaRequired)if(!wdaTree.files.some(item=>item.path===name))fail(`required simulator WDA target is missing: ${name}`);
  if(!wdaTree.files.some(item=>item.path.startsWith('Products/Debug-iphonesimulator/')))fail('simulator WDA Products are empty');
  const wdaRunnerInfo=(await bundleExecutable(path.join(wdaProductsRoot,wdaRunnerApp),'simulator WDA runner')).info;
  await bundleExecutable(path.join(wdaProductsRoot,wdaTestBundleRelative.slice('Debug-iphonesimulator/'.length)),'simulator WDA test bundle');
  const wdaFrameworkDirs=wdaTree.directories.filter(name=>name.startsWith('Products/Debug-iphonesimulator/')&&name.endsWith('.framework'));
  if(!wdaFrameworkDirs.length)fail('simulator WDA has no frameworks');
  for(const relative of wdaFrameworkDirs)await bundleExecutable(path.join(wdaSource,relative),'simulator WDA framework','framework');
  await validateXctestrun(path.join(wdaProducts,wdaManifest.xctestrun),wdaProducts,{targetName:'WebDriverAgentRunner',hostRelative:wdaRunnerRelative,testBundleRelative:wdaTestBundleRelative,dependentRelative:[wdaRunnerRelative,wdaTestBundleRelative,wdaFrameworkRelative],label:'simulator WDA'});
  if(wdaRunnerInfo.CFBundleIdentifier!=='com.facebook.WebDriverAgentRunner.xctrunner')fail('simulator WDA runner has an unexpected bundle identifier');
  await mkdir(path.join(temporary,'ios-wda'),{recursive:true});
  await cp(wdaSource,path.join(temporary,'ios-wda/simulator'),{recursive:true,errorOnExist:true,force:false});
  const stagedWda=await tree(path.join(temporary,'ios-wda/simulator'),'copied simulator WDA');
  exactPaths(stagedWda.files.map(item=>item.path),wdaTree.files.map(item=>item.path),'copied simulator WDA files');
  for(let index=0;index<wdaTree.files.length;index++)if(stagedWda.files[index].sha256!==wdaTree.files[index].sha256)fail(`copied simulator WDA hash mismatch: ${wdaTree.files[index].path}`);

  for(const [relative,name] of notices){
    const input=await sourcePath(relative,'upstream notice');
    await copyVerified(input,path.join(temporary,'notices',name),`upstream notice ${name}`);
  }
  const staged=await tree(temporary,'new staged assets');
  const stagedNames=new Set(staged.files.map(item=>item.path));
  for(const required of ['vela-helper.apk','vela-helper.json',...wdaRequired.map(name=>'ios-wda/simulator/'+name),...notices.map(([,name])=>'notices/'+name)])if(!stagedNames.has(required))fail(`required staged target is missing: ${required}`);
  const inventory={schema:1,kind:'vela-native-assets',files:staged.files};
  await writeFile(path.join(temporary,'inventory.json'),JSON.stringify(inventory,null,2)+'\n',{mode:0o644,flag:'wx'});
  const finalTree=await tree(temporary,'final staged assets');
  for(const name of finalTree.files.map(item=>item.path))if(!outputs.some(output=>name===output||name.startsWith(output+'/')))fail(`staged output is outside the allowlist: ${name}`);
  const inventoryOnDisk=await jsonFile(path.join(temporary,'inventory.json'),'distribution inventory');
  if(inventoryOnDisk.schema!==1||inventoryOnDisk.kind!=='vela-native-assets'||!Array.isArray(inventoryOnDisk.files))fail('generated distribution inventory is invalid');
  exactPaths(inventoryOnDisk.files.map(item=>item.path),staged.files.map(item=>item.path),'distribution inventory');
  for(const item of inventoryOnDisk.files){
    safeRelative(item.path,'distribution inventory path');
    if(!Number.isSafeInteger(item.bytes)||item.bytes<=0||!/^[a-f0-9]{64}$/.test(item.sha256))fail(`invalid distribution inventory record for ${item.path}`);
    const actual=finalTree.files.find(file=>file.path===item.path);
    if(!actual||actual.bytes!==item.bytes||actual.sha256!==item.sha256)fail(`copied asset inventory mismatch: ${item.path}`);
  }

  if(assetRootStat){
    backup=path.join(packageDir,`.native-assets-backup-${process.pid}-${randomUUID()}`);
    await fs.promises.rename(target,backup);
  }
  try{await fs.promises.rename(temporary,target);}
  catch(replaceError){
    if(backup){
      try{await fs.promises.rename(backup,target);backup=undefined;}
      catch(restoreError){
        throw new Error(`Native asset replacement failed (${replaceError.message}); restoring the previous assets also failed (${restoreError.message}). Recoverable original assets remain at ${backup}`,{cause:new AggregateError([replaceError,restoreError],'asset replacement and rollback failed')});
      }
    }
    throw replaceError;
  }
  if(backup){
    const previous=backup;
    try{await rm(previous,{recursive:true,force:false});backup=undefined;}
    catch(error){throw new Error(`Native assets were replaced, but the previous backup could not be removed; recoverable copy remains at ${previous} (${error.message})`,{cause:error});}
  }
  console.log(`Staged and verified ${inventory.files.length} native asset files at packages/device/assets; physical iOS products and signing material are excluded.`);
}finally{
  await rm(temporary,{recursive:true,force:true}).catch(()=>{});
}
