import { createHash } from 'node:crypto';
import { readFile, readdir, realpath, stat } from 'node:fs/promises';
import { isAbsolute, join } from 'node:path';
import type { Project } from './contracts.js';

type Kind='view_under_player'|'tianma_feed'|'story_feed';
const fileName=/^[a-zA-Z0-9_.-]+\.json$/;
// JSON.parse rounds large identifiers. Carry their original numeric token to
// the Go patcher so a catalog fixture is not silently changed on injection.
const exactNumberKey='__mtest_exact_json_number__';
function parseFixture(raw:string){
 return JSON.parse(raw,(_key:string,value:unknown,...extra:unknown[])=>{
 const context=extra[0] as {source?:string}|undefined;
  if(typeof value==='number'&&!Number.isSafeInteger(value)){
   if(!context?.source)throw new Error('This Node runtime cannot preserve the fixture number exactly');
   return {[exactNumberKey]:context.source};
  }
  return value;
 });
}
function candidates(data:any):{kind:Kind;index:number;cardType:string}[]{
 const result:{kind:Kind;index:number;cardType:string}[]=[];
 const view=data?.cm?.sourceContentItem;
 if(Array.isArray(view))for(const [index,item] of view.entries())if(item?.sourceContent?.['@type']==='type.googleapis.com/bilibili.ad.v1.SourceContentDto'&&item.sourceContent.adContent)result.push({kind:'view_under_player',index,cardType:String(item.sourceContent.adContent.cardType??'')});
 const feed=data?.data?.items;
 if(Array.isArray(feed))for(const [index,item] of feed.entries()){
  if(item?.ad_info&&item.card_type)result.push({kind:'tianma_feed',index,cardType:String(item.ad_info.card_type??item.card_type)});
  else if(item?.ad_info&&item.player_args&&item.card_goto)result.push({kind:'story_feed',index,cardType:String(item.ad_info.card_type??item.card_goto)});
 }
 return result;
}
async function fixture(project:Project,id:string){
 const match=/^(\d+):([a-zA-Z0-9_.-]+\.json)$/.exec(id);if(!match||!fileName.test(match[2]!))throw new Error('Invalid fixture identifier');
 const root=project.fixtureRoots[Number(match[1])];if(!root||!isAbsolute(root))throw new Error('Fixture root is not configured');
 const actualRoot=await realpath(root),path=join(actualRoot,match[2]!);if((await realpath(path))!==path)throw new Error('Fixture symlink is not allowed');
 const size=(await stat(path)).size;if(size>3_000_000)throw new Error('Fixture file exceeds 3 MB');
 const raw=await readFile(path);const data=parseFixture(raw.toString('utf8'));
 return{path,data,hash:createHash('sha256').update(raw).digest('hex')};
}
export async function listAdFixtures(project:Project){
 const results:{id:string;path:string;sha256:string;candidates:ReturnType<typeof candidates>}[]=[];
 for(const [rootIndex,root] of project.fixtureRoots.entries()){
  if(!isAbsolute(root))throw new Error('Fixture root must be absolute');
  const names=(await readdir(root)).filter(name=>fileName.test(name)).slice(0,2000);
  for(const name of names){
   try{const found=await fixture(project,`${rootIndex}:${name}`);const entries=candidates(found.data);if(entries.length)results.push({id:`${rootIndex}:${name}`,path:found.path,sha256:found.hash,candidates:entries});}
   catch(e:any){if(e?.code==='ENOENT'||/exceeds 3 MB|symlink/.test(e?.message??''))continue;throw e;}
  }
 }
 return results;
}
export async function readAdFixture(project:Project,id:string,kind:Kind,index:number){
 const found=await fixture(project,id);
 if(!Number.isInteger(index)||index<0||!candidates(found.data).some(c=>c.kind===kind&&c.index===index))throw new Error('Fixture candidate is not an advertisement of the requested placement');
 const item=kind==='view_under_player'?found.data.cm.sourceContentItem[index]:found.data.data.items[index];
 return{source:found.path,sha256:found.hash,kind,index,item};
}
