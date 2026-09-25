import path from 'node:path';
import { access } from 'node:fs/promises';
import { Store, id } from './store.js';
import { runCommand } from './devices.js';

/** Company adapter: source discovery only. Standard protobuf compilation stays in the core. */
export async function prepareBapi(store:Store,root:string,methods:string[]){
  root=path.resolve(root);
  const revision=(await runCommand('git',['-C',root,'rev-parse','HEAD'])).toString().trim();
  const dirty=(await runCommand('git',['-C',root,'status','--porcelain'])).toString().trim()!=='';
  const files=new Set<string>();const unresolved:string[]=[];
  for(const method of methods){
    const service=/^\/([A-Za-z_]\w*(?:\.[A-Za-z_]\w*)+)\/[A-Za-z_]\w*$/.exec(method)?.[1];
    if(!service){unresolved.push(method);continue;}
    const parts=service.split('.');parts.pop();const pkg=parts.join('.');
    try{
      const hits=(await runCommand('rg',['-l','--glob','*.proto',`^package\\s+${pkg.replaceAll('.','\\.')}\\s*;`,root],30000)).toString().trim().split('\n').filter(Boolean);
      if(!hits.length)unresolved.push(method);
      for(const file of hits)files.add(path.relative(root,file));
    }catch{unresolved.push(method);}
  }
  if(!files.size)throw new Error('当前 bapi checkout 未找到所需服务声明');
  const roots=[root];try{await access(path.join(root,'third_party'));roots.push(path.join(root,'third_party'));}catch{}
  const manifest={format:'mtest-proto-source',roots,files:[...files].sort(),provenance:{revision,dirty,sourceRoot:root,installedAppSchemaMatch:'not-established'},unresolved};
  const key=id('bapi');await store.put('schemas',key,manifest,true);
  return{path:store.file('schemas',key+'.json'),...manifest};
}
