import {createHash} from 'node:crypto';
import {createReadStream} from 'node:fs';
import {lstat,readdir,readlink,realpath} from 'node:fs/promises';
import path from 'node:path';

export interface AppContentIdentity {algorithm:'sha256';scope:'installed-package-set'|'installed-bundle';digest:string;files:number}
export function verifiedAppContent(identity:Record<string,unknown>):boolean{
 const value=identity.contentIdentity as Partial<AppContentIdentity>|undefined;
 return value?.algorithm==='sha256'&&['installed-package-set','installed-bundle'].includes(value.scope??'')&&typeof value.digest==='string'&&/^[a-f0-9]{64}$/.test(value.digest)&&Number.isSafeInteger(value.files)&&value.files!>0;
}

/** Hash every installed bundle file, including debug dylibs, frameworks and resources. */
export async function installedBundleContent(directory:string):Promise<AppContentIdentity>{
 const root=await realpath(directory),hash=createHash('sha256');let files=0;
 const inventory=async()=>{
  const entries:Array<{name:string;file:string;stamp:string;kind:'file'|'directory'|'link';link?:string}>=[];
  const visit=async(file:string,name:string,ancestors:Set<string>)=>{
   const stat=await lstat(file,{bigint:true}),stamp=[stat.dev,stat.ino,stat.size,stat.mtimeNs,stat.ctimeNs,stat.mode].join(':');
   if(entries.length>=50000)throw new Error('Installed bundle inventory exceeds 50000 entries');
   if(stat.isSymbolicLink()){
    const link=await readlink(file),target=await realpath(file);
    if(target!==root&&!target.startsWith(root+path.sep))throw new Error('Installed bundle links outside its verified content');
    entries.push({name,file,stamp,kind:'link',link});await visit(target,name+'/link-target',ancestors);return;
   }
   if(stat.isDirectory()){
    const resolved=await realpath(file);if(ancestors.has(resolved))throw new Error('Installed bundle contains a directory cycle');
    entries.push({name,file,stamp,kind:'directory'});const parents=new Set(ancestors).add(resolved);
    for(const child of (await readdir(file)).sort())await visit(path.join(file,child),name+'/'+child,parents);
   }else if(stat.isFile())entries.push({name,file,stamp,kind:'file'});
   else throw new Error('Installed bundle contains an unsupported file type');
  };
  await visit(root,'',new Set());return entries;
 };
 const before=await inventory();
 for(const entry of before){
  hash.update(JSON.stringify([entry.name,entry.kind,entry.link??null])+'\n');
  if(entry.kind==='file'){files++;const content=createHash('sha256');for await(const chunk of createReadStream(entry.file))content.update(chunk);hash.update(content.digest('hex')+'\n');}
 }
 const after=await inventory();if(JSON.stringify(before)!==JSON.stringify(after))throw new Error('Installed bundle changed during byte verification');
 if(!files)throw new Error('Installed bundle has no verified files');
 return{algorithm:'sha256',scope:'installed-bundle',digest:hash.digest('hex'),files};
}
