import {execFile,spawn} from 'node:child_process';
import {createHash} from 'node:crypto';
import {promisify,parseArgs} from 'node:util';
import {readFile,writeFile,mkdir,mkdtemp,stat,copyFile,realpath,rm} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath,pathToFileURL} from 'node:url';
import {releaseProfile,stageProduct,packProduct,prepareDesktop,desktopBuilderArgs} from './pack-product.mjs';

const exec=promisify(execFile),root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const {values}=parseArgs({options:{mode:{type:'string',default:'candidate'},profile:{type:'string',default:'core'},check:{type:'boolean'},output:{type:'string'}}});
const profile=releaseProfile(values.profile);
if(!['candidate','production'].includes(values.mode))throw Error('--mode must be candidate or production');
const production=values.mode==='production',manifest=JSON.parse(await readFile(path.join(root,'package.json'),'utf8'));
const gitHead=(await exec('git',['rev-parse','HEAD'],{cwd:root})).stdout.trim();
const dirty=(await exec('git',['status','--porcelain'],{cwd:root})).stdout.trim()!=='';
const blockers=[];
if(process.platform!=='darwin'||process.arch!=='arm64')blockers.push('This delivery target requires macOS arm64');
for(const [name,file,args] of [['Xcode','xcodebuild',['-version']],['Go','go',['version']],['Python','python3',['--version']]]){
 try{await exec(file,args,{timeout:10000});}catch{blockers.push(name+' is unavailable');}
}
let signingIdentities='';
try{signingIdentities=(await exec('/usr/bin/security',['find-identity','-v','-p','codesigning'],{timeout:10000})).stdout;}catch{}
const developerIdAvailable=/"Developer ID Application:[^"]+"/.test(signingIdentities);
if(production){
 if(dirty)blockers.push('The reviewed release source must be committed before production packaging');
 const identity=process.env.VILOX_MAC_SIGN_IDENTITY;
 if(!identity?.startsWith('Developer ID Application:')||!signingIdentities.includes('"'+identity+'"'))blockers.push('Install a valid Developer ID Application certificate and set VILOX_MAC_SIGN_IDENTITY');
 if(!process.env.APPLE_KEYCHAIN_PROFILE)blockers.push('Configure a notarytool keychain profile and set APPLE_KEYCHAIN_PROFILE');
 const key=process.env.VILOX_ANDROID_RELEASE_KEYSTORE;
 if(!key||!await stat(key).then(info=>info.isFile(),()=>false))blockers.push('Set VILOX_ANDROID_RELEASE_KEYSTORE to an existing publisher keystore');
 else if(await realpath(key)===await realpath(path.join(root,'android-helper/build/vilox-development.keystore')).catch(()=>''))blockers.push('The local Android development key cannot be used for production');
 if(!process.env.VILOX_ANDROID_RELEASE_ALIAS)blockers.push('Set VILOX_ANDROID_RELEASE_ALIAS');
 if(!process.env.VILOX_ANDROID_STORE_PASSWORD||!process.env.VILOX_ANDROID_KEY_PASSWORD)blockers.push('Provide Android signing passwords through VILOX_ANDROID_STORE_PASSWORD and VILOX_ANDROID_KEY_PASSWORD');
}
const readiness={mode:values.mode,profile,version:manifest.version,host:{platform:process.platform,arch:process.arch},gitHead,sourceDirty:dirty,developerIdAvailable,ready:blockers.length===0,blockers};
if(values.check){console.log(JSON.stringify(readiness,null,2));process.exitCode=readiness.ready?0:2;}
else if(blockers.length){console.error(JSON.stringify(readiness,null,2));process.exitCode=2;}
else{
 const base=path.resolve(values.output??path.join(root,'build/delivery'));await mkdir(base,{recursive:true});
 const directory=await mkdtemp(path.join(base,manifest.version+'-'+profile+'-'+values.mode+'-'));
 const record={schema:1,...readiness,status:'building',startedAt:new Date().toISOString(),steps:[],artifacts:[],checks:{},limitations:production?[]:['Development signing; this is a local acceptance candidate, not a Gatekeeper-ready release.']};
 const environment={...process.env};
 // Only the configured keychain identity is allowed; no implicit certificate import.
 delete environment.CSC_LINK;delete environment.CSC_KEY_PASSWORD;
 if(production)for(const key of ['APPLE_ID','APPLE_APP_SPECIFIC_PASSWORD','APPLE_TEAM_ID','APPLE_API_KEY','APPLE_API_KEY_ID','APPLE_API_ISSUER'])delete environment[key];
 async function run(name,file,args){
  const startedAt=new Date().toISOString();console.log('Vilox delivery: '+name);
  await new Promise((resolve,reject)=>{
   const child=spawn(file,args,{cwd:root,env:environment,stdio:'inherit'});
   child.once('error',reject);child.once('exit',(code,signal)=>code===0?resolve():reject(Error(name+' failed (code='+code+', signal='+signal+')')));
  });
  record.steps.push({name,startedAt,finishedAt:new Date().toISOString()});
 }
 async function artifact(file){
  const bytes=await readFile(file);
  record.artifacts.push({path:path.relative(directory,file),bytes:bytes.length,sha256:createHash('sha256').update(bytes).digest('hex')});
 }
 let stage;
 try{
  const oldHelper=await readFile(path.join(root,'bin/vilox-helper.json'),'utf8').then(JSON.parse,()=>undefined);
  await run('Android helper','python3',['scripts/build-helper.py',...(production?['--release','--keystore',process.env.VILOX_ANDROID_RELEASE_KEYSTORE,'--key-alias',process.env.VILOX_ANDROID_RELEASE_ALIAS]:[])]);
  const helper=JSON.parse(await readFile(path.join(root,'bin/vilox-helper.json'),'utf8'));
  if(production&&(helper.signing!=='release'||!helper.signerSha256||oldHelper?.signing?.startsWith('development')&&oldHelper.signerSha256===helper.signerSha256))throw Error('Publisher Android signature was not verified');
  record.androidHelper={version:helper.version,versionCode:helper.versionCode,collectorRevision:helper.collectorRevision,signing:helper.signing,signerSha256:helper.signerSha256,sha256:helper.sha256};
  await run('iOS simulator runner',process.execPath,['scripts/build-ios-wda.mjs']);
  await run('Host OCR',process.execPath,['scripts/build-host-ocr.mjs']);
  await run('Product TypeScript build','npm',['run','build:ts']);
  await run('Product web build','npm',['run','build:web']);
  await run('Desktop icon','npm',['run','build:icon']);
  await run('Verified device resources','npm',['run','test:native-staging']);
  await run('License inventory','npm',['run','check:licenses']);
  await run('Dependency SBOM','npm',['run','sbom']);
  await copyFile(path.join(root,'build/sbom.cdx.json'),path.join(directory,'sbom.cdx.json'));await artifact(path.join(directory,'sbom.cdx.json'));
  record.dependencyInventoryScope='Repository lockfile inventory, including development dependencies; artifact contents are recorded separately.';
  stage=await stageProduct({root,profile});
  const archives=await packProduct(stage,directory);
  record.network={sha256:stage.network.sha256,bytes:stage.network.bytes,profile};
  for(const archive of archives)await artifact(archive.path);
  const packageReport=path.join(directory,'package-acceptance.json');
  await run('Exact archives in an empty consumer',process.execPath,['scripts/test-packages.mjs','--profile',profile,'--archives',directory,'--clean','--report',packageReport,...(production?[]:['--keep'])]);
  record.checks.packages=JSON.parse(await readFile(packageReport,'utf8'));await artifact(packageReport);
  const desktop=path.join(directory,'desktop');
  await prepareDesktop(stage,archives,{environment});
  const builderArgs=await desktopBuilderArgs(stage,desktop,{root,production});
  await run('Desktop packaging',process.execPath,builderArgs);
  const app=path.join(desktop,'mac-arm64/Vilox.app'),desktopReport=path.join(directory,'desktop-acceptance.json');
  if(!production)await run('Local Desktop signature','/usr/bin/codesign',['--force','--deep','--sign','-','--timestamp=none',app]);
  await exec('/usr/bin/codesign',['--verify','--deep','--strict',app],{timeout:30000});
  environment.VILOX_DESKTOP_PACKAGE_REPORT=desktopReport;
  await run('Installed Desktop resources',process.execPath,['scripts/test-desktop-package.mjs',app,'--profile',profile,'--staged-product',stage.product]);
  record.checks.desktop=JSON.parse(await readFile(desktopReport,'utf8'));await artifact(desktopReport);
  if(production){
   await exec('/usr/bin/codesign',['--verify','--deep','--strict',app],{timeout:30000});
   const signature=await exec('/usr/bin/codesign',['--display','--verbose=4',app],{timeout:10000});
   if(!signature.stderr.includes('Authority=Developer ID Application:')||!signature.stderr.includes('runtime')||!signature.stderr.includes('Timestamp='))throw Error('Desktop lacks a timestamped Developer ID hardened runtime signature');
   await exec('xcrun',['stapler','validate',app],{timeout:60000});
   await exec('/usr/sbin/spctl',['--assess','--type','execute',app],{timeout:60000});
   record.checks.signing={developerId:true,hardenedRuntime:true,timestamp:true,notarizationTicket:true,gatekeeper:true};
  }
  const archive=path.join(directory,'Vilox-'+manifest.version+'-mac-arm64.zip');
  await exec('/usr/bin/ditto',['-c','-k','--sequesterRsrc','--keepParent',app,archive],{timeout:120000});
  await artifact(archive);
  const runtimeEnvironment={...environment,ELECTRON_RUN_AS_NODE:'1'};for(const key of ['VILOX_DEVICE_ASSETS','VILOX_IOS_WDA_ROOT','VILOX_HELPER_APK','VILOX_NETWORK_BINARY'])delete runtimeEnvironment[key];
  const runtimeModule=pathToFileURL(path.join(app,'Contents/Resources/app.asar/dist/runtime-identity.js')).href;
  record.runtimeId=(await exec(path.join(app,'Contents/MacOS/Vilox'),['--input-type=module','-e','import {runtimeIdentity} from '+JSON.stringify(runtimeModule)+';console.log(await runtimeIdentity());'],{env:runtimeEnvironment,timeout:30000})).stdout.trim();
  if(production&&((await exec('git',['rev-parse','HEAD'],{cwd:root})).stdout.trim()!==gitHead||(await exec('git',['status','--porcelain'],{cwd:root})).stdout.trim()))throw Error('Release source changed during production packaging');
  record.status=production?'production-verified':'candidate-verified';record.finishedAt=new Date().toISOString();
  await copyFile(path.join(stage.product,'README.md'),path.join(directory,'README.md'));await artifact(path.join(directory,'README.md'));
  await writeFile(path.join(directory,'SHA256SUMS'),record.artifacts.map(file=>file.sha256+'  '+file.path).join('\n')+'\n');
 }catch(error){record.status='failed';record.failure=String(error.message??error);process.exitCode=1;}
 finally{if(stage)await rm(stage.directory,{recursive:true,force:true});}
 await writeFile(path.join(directory,'delivery.json'),JSON.stringify(record,null,2)+'\n');
 console.log(JSON.stringify({status:record.status,delivery:path.join(directory,'delivery.json'),failure:record.failure},null,2));
}
