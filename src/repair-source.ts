import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {realpath,lstat,readFile,readlink} from 'node:fs/promises';
import path from 'node:path';
import {bytesHash,digest} from './store.js';

const exec=promisify(execFile);
/** Local source identity, including staged/unstaged edits and nonignored new files.
 * Ignored build products are not source provenance. No Git/index writes occur. */
export async function repairSource(repository:string){
 const root=await realpath(repository);
 const git=async(...args:string[])=>(await exec('git',['-C',root,...args],{maxBuffer:32*1024*1024,timeout:30000,env:{...process.env,GIT_OPTIONAL_LOCKS:'0'}})).stdout;
 if(await realpath((await git('rev-parse','--show-toplevel')).trim())!==root)throw Error('Repair repository must be the exact Git worktree root');
 async function capture(){
  const head=(await git('rev-parse','HEAD')).trim(),branch=(await git('symbolic-ref','--quiet','--short','HEAD').catch((error:any)=>{if(error.code!==1)throw error;return '';})).trim();
  const status=await git('status','--porcelain=v1','-z','--untracked-files=all');
  const index=await git('ls-files','--stage','-z');
  if(index.split('\0').some(row=>row.startsWith('160000 ')))throw Error('Repair provenance requires a standalone repository; select the owning submodule worktree');
  const diff=await git('diff','--binary','--no-ext-diff','--no-textconv','HEAD','--');
  const staged=await git('diff','--cached','--binary','--no-ext-diff','--no-textconv','--');
  const names=(await git('ls-files','--others','--exclude-standard','-z')).split('\0').filter(Boolean).sort();
  if(names.length>2000)throw Error('Too many untracked source files to freeze repair provenance');
  let total=0;const untracked=[];
  for(const name of names){
   const file=path.join(root,name),info=await lstat(file);total+=info.size;
   if(total>32*1024*1024||!info.isFile()&&!info.isSymbolicLink())throw Error('Untracked repair source exceeds the supported snapshot boundary');
   untracked.push({path:name,mode:info.mode,hash:bytesHash(info.isSymbolicLink()?Buffer.from(await readlink(file)):await readFile(file))});
  }
  return{root,head,branch:branch||null,statusHash:bytesHash(Buffer.from(status)),indexHash:bytesHash(Buffer.from(index)),diffSha256:bytesHash(Buffer.from(diff)),stagedSha256:bytesHash(Buffer.from(staged)),untracked};
 }
 const first=await capture(),second=await capture();
 if(digest(first)!==digest(second))throw Error('Source changed while freezing repair provenance');
 return{...second,fingerprint:digest(second)};
}
