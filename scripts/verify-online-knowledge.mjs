import {mkdtemp,writeFile} from 'node:fs/promises';import os from 'node:os';import path from 'node:path';
import {Client} from '@modelcontextprotocol/sdk/client/index.js';import {StdioClientTransport} from '@modelcontextprotocol/sdk/client/stdio.js';import {Store} from '../dist/store.js';import {ProjectSchema} from '../dist/contracts.js';
const root=await mkdtemp(path.join(os.tmpdir(),'mtest-online-knowledge-'));const store=new Store(root);await store.init();await store.put('projects','kntr',ProjectSchema.parse({id:'kntr',name:'知了在线只读验收',appId:'tv.danmaku.bili',repositoryPath:'/Users/aeatho/Android/AndroidStudioProjects/kntr',contextProvider:'kntr-oops'}));
const client=new Client({name:'mtest-live-knowledge-verification',version:'1'});const transport=new StdioClientTransport({command:process.execPath,args:[path.resolve('dist/cli.js'),'--home',root,'mcp'],stderr:'pipe'});
const refs=[];
try{
 await client.connect(transport);
 const call=async(name,args)=>{const result=await client.callTool({name,arguments:{projectId:'kntr',...args}});if(result.isError)throw Error(JSON.stringify(result.content));return JSON.parse(result.content[0].text);};
 await call('mtest_context_contract',{});
 const knowledge=async(args)=>{const result=await call('mtest_context_knowledge',args);if(result.status!=='read')throw Error(result.message);return result;};
 const search=await knowledge({operation:'search',query:'广告知识索引',limit:5});const indexes=[...new Set(search.data.results.filter(r=>r.title==='广告知识索引').map(r=>r.sourceId))];if(indexes.length!==1)throw Error('Index identity is not unique');const indexId=indexes[0];
 const outline=await knowledge({operation:'outline',documentId:indexId});if(outline.bodyRead)throw Error('Outline incorrectly declared a body read');const heading=outline.data.outline.find(x=>x.text==='机器索引');if(!heading)throw Error('Machine index section missing');
 const blocks=await knowledge({operation:'blocks',documentId:indexId,range:`${heading.index}-${heading.index+1}`});if(!blocks.bodyRead)throw Error('Index body missing');const raw=blocks.data.blocks.find(b=>b.type==='codeBlock')?.markdown;if(!raw)throw Error('Machine index JSON missing');const index=JSON.parse(raw.slice(raw.indexOf('{'),raw.lastIndexOf('}')+1));
 const entries=[];function visit(x){if(!x||typeof x!=='object')return;if(x.route_id)entries.push(x);for(const value of Object.values(x))visit(value)}visit(index);
 const placement=entries.find(x=>x.route_id==='AD-SCENE-PAUSED-PAGE');const parent=entries.find(x=>x.route_id===placement?.parent_route_id);if(!placement?.entry_document_id||!parent?.entry_document_id)throw Error('Placement/parent identity missing');
 refs.push({documentId:indexId,title:outline.data.title,sourceVersion:blocks.data.version,blocks:blocks.data.blocks.map(b=>b.index)});
 for(const item of [parent,placement]){const o=await knowledge({operation:'outline',documentId:item.entry_document_id});const doc=await knowledge({operation:'get',documentId:item.entry_document_id});if(!doc.bodyRead)throw Error('Scene body missing');refs.push({documentId:item.entry_document_id,title:o.data.title,sourceVersion:doc.data.mtime,full:true});}
 const technical=placement.on_demand.find(x=>x.when.includes('实现细节与平台验证'));if(!technical)throw Error('No declared technical document');const techOutline=await knowledge({operation:'outline',documentId:technical.document_id});
 for(const title of ['视频头图稳定语义','上报语义','验证方案']){const h=techOutline.data.outline.find(x=>x.text===title);if(!h)throw Error('Missing selected section '+title);const slice=await knowledge({operation:'blocks',documentId:technical.document_id,range:`${h.index}-${h.index+1}`});if(!slice.bodyRead)throw Error('Section has no body');refs.push({documentId:technical.document_id,title:techOutline.data.title,sourceVersion:slice.data.version,section:title,blocks:slice.data.blocks.map(b=>b.index)});}
 const route=await call('mtest_context_route',{operation:'route',query:placement.route_id});if(route.result.route.route_id!==placement.route_id)throw Error('Route mismatch');
 const liveSource=placement.live_sources.find(s=>s.source_type==='technical-plan');const listing=liveSource?await call('mtest_context_knowledge',{operation:'documents',folderId:liveSource.folder_id}):undefined;
 const report={at:new Date().toISOString(),transport:'actual MCP → existing Minions CLI',indexId,parentRouteId:parent.route_id,routeId:placement.route_id,readReferences:refs,folderListing:listing?{folderId:liveSource.folder_id,status:listing.status,code:listing.code,total:listing.data?.total}:null,upstreamBodiesPersisted:false,deviceActions:0};
 await writeFile('artifacts/online-knowledge-mcp-acceptance.json',JSON.stringify(report,null,2));console.log(JSON.stringify(report));
}finally{await client.close();}
