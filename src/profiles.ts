import {WrightCorePolicy,type TestProfile} from '@vela/wright';

export interface ProductProfilePlugin {
  readonly profile:TestProfile;
  readonly operations?:Readonly<Record<string,(input:unknown)=>Promise<unknown>>>;
}
export class ProfileRegistry{
  private readonly plugins=new Map<string,ProductProfilePlugin>();
  private readonly operations=new Map<string,(input:unknown)=>Promise<unknown>>();
  private readonly core=new WrightCorePolicy();
  register(plugin:ProductProfilePlugin){
    if(plugin.profile.id===this.core.id||this.plugins.has(plugin.profile.id))throw new Error(`Duplicate or reserved Vela profile: ${plugin.profile.id}`);
    const operations=Object.entries(plugin.operations??{});for(const [name] of operations)if(this.operations.has(name))throw new Error(`Duplicate Vela profile operation: ${name}`);
    for(const [name,handler] of operations)this.operations.set(name,handler);
    this.plugins.set(plugin.profile.id,plugin);
  }
  profileFor(id?:string){if(id===undefined)return this.core;const plugin=this.plugins.get(id);if(!plugin)throw new Error(`Unknown or uninstalled Vela profile: ${id}`);return plugin.profile;}
  operation(method:string){return this.operations.get(method);}
  list(){return[...this.plugins.values()].map(({profile})=>({id:profile.id,name:profile.name})).sort((a,b)=>a.id.localeCompare(b.id));}
}
export async function loadInstalledProfilePlugins(store:import('./store.js').Store):Promise<ProductProfilePlugin[]>{
  if(process.env.VELA_DISABLE_PROFILES==='1')return[];
  try{const module=await import('./profile-bilibili-plugin.js');return[module.createBilibiliProductPlugin(store)];}
  catch(error){
    if((error as NodeJS.ErrnoException).code==='ERR_MODULE_NOT_FOUND'&&String((error as Error).message).includes('@vela/profile-bilibili'))return[];
    throw error;
  }
}
