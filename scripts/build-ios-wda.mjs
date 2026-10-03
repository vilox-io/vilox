import {createHash} from 'node:crypto';
import {brandIosRunner} from './brand-ios-runner.mjs';
import {execFile} from 'node:child_process';import {promisify,parseArgs} from 'node:util';import {mkdir,readdir,cp,writeFile,readFile} from 'node:fs/promises';import path from 'node:path';import {fileURLToPath} from 'node:url';
const exec=promisify(execFile),root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..'),{values:v}=parseArgs({options:{device:{type:'string'},team:{type:'string'},provision:{type:'boolean'}}});
const physical=!!v.device,kind=physical?'physical':'simulator';if(physical&&(!/^[A-Za-z0-9-]+$/.test(v.device)||!/^[A-Z0-9]{10}$/.test(v.team??'')))throw Error('Physical build requires --device UDID --team TEAM_ID');
const work=path.join(root,'outputs','ios-wda-build',kind);await mkdir(work,{recursive:true});
const args=['build-for-testing','-project',path.join(root,'vendor/WebDriverAgent/WebDriverAgent.xcodeproj'),'-scheme','WebDriverAgentRunner','-destination',physical?`id=${v.device}`:'generic/platform=iOS Simulator','-derivedDataPath',work,'-quiet','IPHONEOS_DEPLOYMENT_TARGET=17.0'];
if(physical){const config=path.join(work,'Signing.xcconfig');await writeFile(config,`DEVELOPMENT_TEAM = ${v.team}\nCODE_SIGN_STYLE = Automatic\nCODE_SIGNING_ALLOWED = YES\nCODE_SIGN_IDENTITY = Apple Development\nPRODUCT_BUNDLE_IDENTIFIER = dev.vela.${v.team.toLowerCase()}.$(PRODUCT_NAME:rfc1034identifier)\n`);args.push('-xcconfig',config);if(v.provision)args.push('-allowProvisioningUpdates','-allowProvisioningDeviceRegistration');}else args.push('CODE_SIGNING_ALLOWED=NO');
await exec('xcodebuild',args,{maxBuffer:8*1024*1024,timeout:300000});const products=path.join(work,'Build/Products'),run=(await readdir(products)).find(n=>n.endsWith('.xctestrun'));if(!run)throw Error('Missing xctestrun');
const target=path.join(root,'bin/ios-wda',kind);await mkdir(target,{recursive:true});await cp(products,path.join(target,'Products'),{recursive:true,force:true});
await brandIosRunner(path.join(target,'Products',physical?'Debug-iphoneos':'Debug-iphonesimulator','WebDriverAgentRunner-Runner.app'),path.join(root,'assets/brand/vela-run.png'),{physical});
const sourceFiles={};
async function hashSources(directory){for(const entry of await readdir(directory,{withFileTypes:true})){if(entry.name.startsWith('.')||entry.name==='build')continue;const file=path.join(directory,entry.name);if(entry.isDirectory())await hashSources(file);else if(entry.isFile())sourceFiles[path.relative(root,file)]=createHash('sha256').update(await readFile(file)).digest('hex');}}
await hashSources(path.join(root,'vendor/WebDriverAgent'));
for(const file of ['scripts/build-ios-wda.mjs','scripts/brand-ios-runner.mjs','assets/brand/vela-run.png'])sourceFiles[file]=createHash('sha256').update(await readFile(path.join(root,file))).digest('hex');
await writeFile(path.join(target,'manifest.json'),JSON.stringify({backend:'vela-vendored-wda',sourceFiles,upstreamCommit:(await readFile(path.join(root,'vendor/WebDriverAgent/UPSTREAM_COMMIT'),'utf8')).trim(),xctestrun:run,kind,...(physical?{team:v.team,deviceId:v.device}:{})},null,2)+'\n');console.log('Built '+kind+' Vela iOS control component');
