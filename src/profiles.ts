import {WrightCorePolicy,type TestProfile} from '@vilox/wright';
import {readFile,realpath} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath,pathToFileURL} from 'node:url';
import {z} from 'zod';

export interface ProductProfilePlugin {
  readonly profile:TestProfile;
  readonly operations?:Readonly<Record<string,(input:unknown)=>Promise<unknown>>>;
}
export class ProfileRegistry{
  private readonly plugins=new Map<string,ProductProfilePlugin>();
  private readonly operations=new Map<string,(input:unknown)=>Promise<unknown>>();
  private readonly core=new WrightCorePolicy();
  register(plugin:ProductProfilePlugin){
    if(plugin.profile.id===this.core.id||this.plugins.has(plugin.profile.id))throw new Error(`Duplicate or reserved Vilox profile: ${plugin.profile.id}`);
    const operations=Object.entries(plugin.operations??{});for(const [name] of operations)if(this.operations.has(name))throw new Error(`Duplicate Vilox profile operation: ${name}`);
    for(const [name,handler] of operations)this.operations.set(name,handler);
    this.plugins.set(plugin.profile.id,plugin);
  }
  profileFor(id?:string){if(id===undefined)return this.core;const plugin=this.plugins.get(id);if(!plugin)throw new Error(`Unknown or uninstalled Vilox profile: ${id}`);return plugin.profile;}
  operation(method:string){return this.operations.get(method);}
  list(){return[...this.plugins.values()].map(({profile})=>({id:profile.id,name:profile.name})).sort((a,b)=>a.id.localeCompare(b.id));}
}
export async function loadInstalledProfilePlugins(store:import('./store.js').Store,createNetworkWorker:()=>import('./network.js').NetworkWorker):Promise<ProductProfilePlugin[]>{
  if(process.env.VILOX_DISABLE_PROFILES==='1')return[];
  const root=await realpath(fileURLToPath(new URL('../',import.meta.url)));
  const manifest=JSON.parse(await readFile(path.join(root,'package.json'),'utf8'));
  const declarations=z.record(z.string().regex(/^[A-Za-z0-9][A-Za-z0-9_.-]*$/),z.object({module:z.string().regex(/^\.\/[^\0]+\.js$/),export:z.string().regex(/^[A-Za-z_$][A-Za-z0-9_$]*$/)}).strict()).parse(manifest.viloxProfiles??{});
  const optional=Object.keys(z.record(z.string(),z.string()).parse(manifest.optionalDependencies??{}));
  const plugins:ProductProfilePlugin[]=[];
  for(const [id,entry]of Object.entries(declarations)){
    const resolved=path.resolve(root,entry.module);
    if(!resolved.startsWith(root+path.sep))throw new Error(`Profile module is outside the product package: ${id}`);
    const modulePath=await realpath(resolved);
    if(!modulePath.startsWith(root+path.sep))throw new Error(`Profile module resolves outside the product package: ${id}`);
    let module:Record<string,unknown>;
    try{module=await import(pathToFileURL(modulePath).href);}
    catch(error){
      const missing=(error as NodeJS.ErrnoException).code==='ERR_MODULE_NOT_FOUND'&&optional.some(name=>String((error as Error).message).startsWith(`Cannot find package '${name}' `));
      if(missing)continue;
      throw error;
    }
    const factory=module[entry.export];if(typeof factory!=='function')throw new Error(`Profile factory is not exported: ${id}`);
    const plugin:ProductProfilePlugin=await factory(store,createNetworkWorker);
    if(plugin?.profile?.id!==id)throw new Error(`Profile declaration and implementation identities differ: ${id}`);
    plugins.push(plugin);
  }
  return plugins;
}
