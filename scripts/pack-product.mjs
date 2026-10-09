import {execFile} from 'node:child_process';
import {createHash} from 'node:crypto';
import {copyFile,chmod,lstat,mkdir,mkdtemp,readFile,rm,writeFile} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {parseArgs,promisify} from 'node:util';

const exec=promisify(execFile);
export const productRoot=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
export function releaseProfile(value='core'){
 if(value!=='core'&&value!=='bilibili')throw Error('--profile must be core or bilibili');
 return value;
}
export function packageDirectories(profile){
 return ['packages/device','packages/wright',...(releaseProfile(profile)==='bilibili'?['packages/profile-bilibili']:[]),'.'];
}
export function releaseManifest(source,profile){
 profile=releaseProfile(profile);
 const manifest=structuredClone(source);
 delete manifest.workspaces;delete manifest.devDependencies;delete manifest.scripts;
 if(manifest.name==='@vela/workbench'){
  manifest.velaDistribution=releaseProfile(profile);
  if(profile==='core'){
   delete manifest.optionalDependencies?.['@vela/profile-bilibili'];
   if(!Object.keys(manifest.optionalDependencies??{}).length)delete manifest.optionalDependencies;
   delete manifest.velaProfiles;
  }
 }
 return manifest;
}
export function excludedProductFile(file,profile){
 return /(?:^|\/)dist\/tests(?:\/|$)/.test(file)||releaseProfile(profile)==='core'&&(
  /^dist\/profile-bilibili-plugin\.(?:js(?:\.map)?|d\.ts(?:\.map)?)$/.test(file)||
  file==='docs/BILIBILI_AUTOMATION.md'||file==='skills/vela-testing/references/bilibili.md');
}
export function assertSafePackageFiles(files){
 for(const file of files){
  if(file.startsWith('/')||file.split('/').includes('..'))throw Error('Unsafe package path: '+file);
  if(/\.(?:p12|p8|mobileprovision|cer|key|pem|csr|keystore|jks)$|(?:^|\/)\.env(?:\.|$)|(?:^|\/)ios-wda\/physical(?:\/|$)|(?:^|\/)dist\/tests(?:\/|$)/i.test(file)||/^(?:output|outputs)\//.test(file))throw Error('Package contains tests, signing material or private resources: '+file);
 }
}
export async function artifactIdentity(file){
 const bytes=await readFile(file);
 return {path:path.resolve(file),bytes:bytes.length,sha256:createHash('sha256').update(bytes).digest('hex')};
}

// Every package is copied into a fresh private staging directory. The source
// manifest, shared build outputs and the caller's output directory are never pruned.
export async function stageProduct({root=productRoot,profile='core'}={}){
 profile=releaseProfile(profile);
 const directory=await mkdtemp(path.join(os.tmpdir(),'vela-product-'+profile+'-'));
 const packages=[];
 try{
  for(const relative of packageDirectories(profile)){
   const source=path.join(root,relative),target=path.join(directory,relative==='.'?'workbench':relative);
   const manifest=releaseManifest(JSON.parse(await readFile(path.join(source,'package.json'),'utf8')),profile);
   const packed=JSON.parse((await exec('npm',['pack','--dry-run','--json','--ignore-scripts','--workspaces=false'],{cwd:source,timeout:120000,maxBuffer:8*1024*1024})).stdout)[0];
   const files=packed.files.map(file=>file.path).filter(file=>!excludedProductFile(file,profile));
   assertSafePackageFiles(files);
   const required=relative==='.'?['dist/cli.js','dist/mcp.js','web-dist/index.html','electron/main.cjs','skills/vela-testing/SKILL.md','skills/vela-testing/assets/vela-icon.png','LICENSE','NOTICE']:['dist/index.js','LICENSE',...(relative==='packages/device'?['assets/inventory.json','NOTICE']:[])];
   for(const file of required)if(!files.includes(file))throw Error(`Missing built product file: ${relative}/${file}; build and stage the product before packaging`);
   for(const file of files){
    if(file==='package.json'||relative==='.'&&file==='bin/vela-network')continue;
    const from=path.join(source,file),to=path.join(target,file),info=await lstat(from);
    if(!info.isFile())throw Error('Expected regular staged file: '+from);
    await mkdir(path.dirname(to),{recursive:true});await copyFile(from,to);await chmod(to,info.mode);
   }
   await mkdir(target,{recursive:true});await writeFile(path.join(target,'package.json'),JSON.stringify(manifest,null,2)+'\n');
   packages.push({directory:target,name:manifest.name,version:manifest.version});
  }
  const product=packages.at(-1).directory;
  await mkdir(path.join(product,'bin'),{recursive:true});
  await exec('go',['build',...(profile==='bilibili'?['-tags','vela_bilibili']:[]),'-o',path.join(product,'bin/vela-network'),'./cmd/vela-network'],{cwd:path.join(root,'network'),timeout:180000,maxBuffer:4*1024*1024});
  const graph=(await exec('go',['list',...(profile==='bilibili'?['-tags','vela_bilibili']:[]),'-deps','./cmd/vela-network'],{cwd:path.join(root,'network'),timeout:60000,maxBuffer:4*1024*1024})).stdout;
  if(graph.includes('/providers/bilibili')!==(profile==='bilibili'))throw Error('Network dependency graph does not match the selected profile');
  return {directory,product,packages,profile,network:await artifactIdentity(path.join(product,'bin/vela-network'))};
 }catch(error){await rm(directory,{recursive:true,force:true});throw error;}
}
export async function packProduct(stage,output){
 await mkdir(output,{recursive:true});
 const archives=[];
 for(const pkg of stage.packages){
  const filename=pkg.name.replace(/^@/,'').replace('/','-')+'-'+pkg.version+'.tgz';
  if(await lstat(path.join(output,filename)).then(()=>true,()=>false))throw Error('Refusing to replace an existing archive: '+path.join(output,filename));
  const result=JSON.parse((await exec('npm',['pack','--json','--ignore-scripts','--workspaces=false','--pack-destination',output],{cwd:pkg.directory,timeout:120000,maxBuffer:8*1024*1024})).stdout)[0];
  assertSafePackageFiles(result.files.map(file=>file.path));
  archives.push({...await artifactIdentity(path.join(output,result.filename)),name:pkg.name,version:pkg.version});
 }
 return archives;
}
export async function prepareDesktop(stage,archives,{environment=process.env}={}){
 const dependencies=archives.filter(archive=>archive.name!=='@vela/workbench').map(archive=>archive.path);
 // Workbench is exactly the tree that npm pack just archived. Local Vela
 // packages are installed into it; no workspace link can pull the full product back in.
 await exec('npm',['install','--omit=dev','--ignore-scripts','--no-save','--package-lock=false','--workspaces=false',...dependencies],{cwd:stage.product,env:environment,timeout:300000,maxBuffer:8*1024*1024});
 const installed=JSON.parse(await readFile(path.join(stage.product,'package.json'),'utf8'));
 if(installed.velaDistribution!==stage.profile)throw Error('Desktop staging changed the selected product');
 if(stage.profile==='core'&&await lstat(path.join(stage.product,'node_modules/@vela/profile-bilibili')).then(()=>true,()=>false))throw Error('Core Desktop unexpectedly installed the Bilibili profile');
}
export async function desktopBuilderArgs(stage,output,{root=productRoot,production=false}={}){
 await exec('swift',['scripts/build-icon.swift'],{cwd:root,timeout:60000,maxBuffer:1024*1024});
 const electron=JSON.parse(await readFile(path.join(root,'node_modules/electron/package.json'),'utf8'));
 return [path.join(root,'node_modules/electron-builder/out/cli/cli.js'),'--projectDir',stage.product,'--config',path.join(root,production?'electron-builder.release.cjs':'electron-builder.yml'),'--mac','--dir','--publish','never','-c.electronVersion='+electron.version,'-c.electronDist='+path.join(root,'node_modules/electron/dist'),'-c.mac.icon='+path.join(root,'assets/Vela.icns'),'-c.directories.output='+path.resolve(output),...(production?['-c.extends='+path.join(root,'electron-builder.yml'),'-c.mac.entitlements='+path.join(root,'assets/entitlements.mac.plist'),'-c.mac.entitlementsInherit='+path.join(root,'assets/entitlements.mac.plist')]:[])];
}

if(process.argv[1]&&path.resolve(process.argv[1])===fileURLToPath(import.meta.url)){
 const {values}=parseArgs({options:{profile:{type:'string',default:'core'},output:{type:'string'},desktop:{type:'boolean'}}});
 const profile=releaseProfile(values.profile),base=path.resolve(values.output??path.join(productRoot,values.desktop?'build/desktop':'build/packages'));
 await mkdir(base,{recursive:true});
 const output=await mkdtemp(path.join(base,profile+'-'));
 let stage;
 try{
  if(values.desktop){
   for(const script of ['build:ts','build:web','stage:device'])await exec('npm',['run',script],{cwd:productRoot,timeout:180000,maxBuffer:8*1024*1024});
  }
  stage=await stageProduct({profile});
  const archives=await packProduct(stage,output);
  if(values.desktop){await prepareDesktop(stage,archives);await exec(process.execPath,await desktopBuilderArgs(stage,path.join(output,'desktop')),{cwd:productRoot,timeout:300000,maxBuffer:8*1024*1024});}
  await writeFile(path.join(output,'packages.json'),JSON.stringify({profile,archives,network:{path:'@vela/workbench/bin/vela-network',bytes:stage.network.bytes,sha256:stage.network.sha256}},null,2)+'\n');
  console.log(JSON.stringify({profile,output,...(values.desktop?{desktop:path.join(output,'desktop/mac-arm64/Vela.app')}:{}),archives:archives.map(archive=>archive.path)},null,2));
 }finally{if(stage)await rm(stage.directory,{recursive:true,force:true});}
}
