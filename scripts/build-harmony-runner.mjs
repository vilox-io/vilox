import {execFile as execFileCallback} from 'node:child_process';
import {createHash,randomUUID} from 'node:crypto';
import {copyFile,mkdir,mkdtemp,readFile,readdir,rename,rm,writeFile,lstat} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {promisify} from 'node:util';
import {unzipSync} from 'fflate';

const execFile=promisify(execFileCallback);
const root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const project=path.join(root,'harmony-runner');
const destination=path.join(root,'bin/harmony-runner/simulator');
const sdk=process.env.DEVECO_SDK_HOME??'/Applications/DevEco-Studio.app/Contents/sdk';
const hvigor=process.env.VELA_HVIGOR_PATH??'/Applications/DevEco-Studio.app/Contents/tools/hvigor/bin/hvigorw';
const sha256=bytes=>createHash('sha256').update(bytes).digest('hex');

async function sources(){
  const files=[];
  async function visit(directory,relative=''){
    for(const entry of await readdir(directory,{withFileTypes:true})){
      if(entry.name.startsWith('.')||['build','oh_modules'].includes(entry.name))continue;
      const next=relative?relative+'/'+entry.name:entry.name;
      if(entry.isSymbolicLink())throw Error(`Harmony source contains a symlink: ${next}`);
      if(entry.isDirectory())await visit(path.join(directory,entry.name),next);
      else if(entry.isFile())files.push('harmony-runner/'+next);
    }
  }
  await visit(project);
  return Object.fromEntries(await Promise.all(files.sort().map(async relative=>[relative,sha256(await readFile(path.join(root,relative)))])));
}

function moduleInfo(bytes,label){
  let parsed;
  try{parsed=JSON.parse(Buffer.from(unzipSync(bytes)['module.json']).toString('utf8'));}
  catch{throw Error(`${label} is not a HAP with a valid module.json`);}
  if(parsed.app?.bundleName!=='dev.vela.run'||parsed.app?.versionCode!==1)throw Error(`${label} has the wrong Vela Run identity`);
  return parsed;
}

const outputs=[
  ['default','entry-default-unsigned.hap','entry-main.hap','entry'],
  ['ohosTest','entry-ohosTest-unsigned.hap','entry-test.hap','entry_test'],
];
for(const [target] of outputs){
  await execFile(hvigor,['--mode','module','-p','product=default','-p',`module=entry@${target}`,'assembleHap','--no-daemon'],
    {cwd:project,env:{...process.env,DEVECO_SDK_HOME:sdk},timeout:120000,maxBuffer:8*1024*1024});
}
const artifacts=[];
for(const [target,output,name,module] of outputs){
  const file=path.join(project,'entry/build/default/outputs',target,output);
  const bytes=await readFile(file),metadata=moduleInfo(bytes,name);
  if(metadata.module?.name!==module)throw Error(`${name} contains the wrong module`);
  if(module==='entry'&&metadata.module.abilities?.some(ability=>ability.exported===true))throw Error('Vela Run host must not expose a launcher Ability');
  if(module==='entry_test'&&!metadata.module.abilities?.some(ability=>ability.name==='TestAbility'))throw Error('Vela Run test Ability is absent');
  artifacts.push({source:file,name,bytes:bytes.length,sha256:sha256(bytes)});
}
const staging=await mkdtemp(path.join(root,'bin/.harmony-runner-stage-'));
try{
  for(const artifact of artifacts)await copyFile(artifact.source,path.join(staging,artifact.name));
  const manifest={protocol:1,kind:'simulator',bundleName:'dev.vela.run',versionCode:1,
    files:Object.fromEntries(artifacts.map(({name,bytes,sha256})=>[name,{bytes,sha256}])),sourceFiles:await sources()};
  await writeFile(path.join(staging,'manifest.json'),JSON.stringify(manifest,null,2)+'\n',{flag:'wx'});
  await mkdir(path.dirname(destination),{recursive:true});
  let existing;
  try{existing=await lstat(destination);}catch(error){if(error.code!=='ENOENT')throw error;}
  if(existing&&(existing.isSymbolicLink()||!existing.isDirectory()))throw Error('Refusing to replace an unowned Harmony runner output');
  const backup=destination+'.previous-'+randomUUID();
  if(existing)await rename(destination,backup);
  try{await rename(staging,destination);}
  catch(error){if(existing)await rename(backup,destination);throw error;}
  if(existing)await rm(backup,{recursive:true});
  console.log('Built Vela Run simulator HAP pair:',artifacts.map(a=>a.name).join(', '));
}finally{await rm(staging,{recursive:true,force:true});}
