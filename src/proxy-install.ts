import {cp,readFile,mkdir,rename,rm,access,writeFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {randomUUID} from 'node:crypto';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {networkBinary} from './native-assets.js';
import {proxyRoot,proxyStatus} from './proxy-daemon.js';
import {installProxySupervisor} from './proxy-supervisor.js';
/** Copies the installed production dependency graph into a daemon-owned runtime.
 * Product upgrades may remove their old SDK; this runtime stays self-contained. */
export async function installProxyRuntime(home:string){
 const status=await proxyStatus(home);if(!['not_configured','stopped','failed'].includes(status.state))throw Error('Stop the exact proxy before updating its independent runtime');
 const product=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..'),manifest=JSON.parse(await readFile(path.join(product,'package.json'),'utf8'));if(!manifest.viloxDistribution)throw Error('Install the verified product distribution before staging its proxy runtime');
 const dependencies=path.resolve(path.dirname(fileURLToPath(import.meta.resolve('@vilox/device'))),'../../..'),root=proxyRoot(home),destination=path.join(root,'runtime'),stage=destination+'.stage-'+randomUUID(),previous=destination+'.previous-'+randomUUID();await mkdir(stage,{recursive:true,mode:0o700});
 try{
  await cp(dependencies,path.join(stage,'node_modules'),{recursive:true,force:false,errorOnExist:true});
  const workbench=path.join(stage,'node_modules/@vilox/workbench');if(!await access(workbench).then(()=>true,()=>false))await cp(product,workbench,{recursive:true,filter:(src)=>src!==path.join(product,'node_modules')});
  const environment:NodeJS.ProcessEnv={...process.env,ELECTRON_RUN_AS_NODE:'1'};for(const key of ['VILOX_DEVICE_ASSETS','VILOX_IOS_WDA_ROOT','VILOX_HELPER_APK','VILOX_NETWORK_BINARY'])delete environment[key];
  const runtimeFile=path.join(workbench,'dist/runtime-identity.js'),runtime=(await promisify(execFile)(process.execPath,['--input-type=module','-e',`import {runtimeIdentity} from ${JSON.stringify('file://'+runtimeFile)};console.log(await runtimeIdentity());`],{env:environment,timeout:30000,maxBuffer:65536})).stdout.trim();
  if(!/^[a-f0-9]{64}$/.test(runtime))throw Error('Independent runtime identity unavailable');
  await mkdir(path.join(root,'bin'),{recursive:true,mode:0o700});const binary=path.join(root,'bin/vilox-network'),binaryStage=binary+'.stage-'+randomUUID();await cp(networkBinary(),binaryStage);await rename(binaryStage,binary);
  const existed=await access(destination).then(()=>true,()=>false);if(existed)await rename(destination,previous);try{await rename(stage,destination);}catch(error){if(existed)await rename(previous,destination);throw error;}
  const supervisor=await installProxySupervisor(home);await writeFile(path.join(root,'runtime-installation.json'),JSON.stringify({runtime,version:manifest.version,profile:manifest.viloxDistribution,supervisor,installedAt:new Date().toISOString()})+'\n',{mode:0o600});if(existed)await rm(previous,{recursive:true});return{installed:true,runtime,version:manifest.version,path:destination,independentDependencies:true,supervisor};
 }finally{await rm(stage,{recursive:true,force:true});}
}
