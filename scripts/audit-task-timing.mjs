#!/usr/bin/env node
// Audit recorded wall time. Outside-tool time is NOT a measurement of model
// inference: it also contains process startup, network, scheduling and buffering.
import {readFile,readdir} from 'node:fs/promises';
import path from 'node:path';
const home=process.argv[2];if(!home)throw Error('Usage: node scripts/audit-task-timing.mjs VELA_HOME');
const reports=[];
for(const name of await readdir(path.join(home,'tasks'))){
 if(!name.endsWith('.json'))continue;
 const task=JSON.parse(await readFile(path.join(home,'tasks',name),'utf8'));
 let events=[];
 try{events=(await readFile(path.join(home,'runs',task.id,'events.jsonl'),'utf8')).trim().split('\n').filter(Boolean).map(JSON.parse);}catch(error){if(error.code!=='ENOENT')throw error;}
 const start=Date.parse(task.startedAt),turnEnd=events.filter(e=>e.type==='host_event'&&e.data?.type==='turn.completed').at(-1)?.at;
 const end=Date.parse(turnEnd??task.endedAt);const pending=new Map(),calls=[];
 for(const event of events){
  if(event.type!=='host_event'||event.data?.item?.type!=='mcp_tool_call')continue;
  const item=event.data.item,at=Date.parse(event.at);
  if(event.data.type==='item.started')pending.set(item.id,{tool:item.tool,start:at});
  if(event.data.type==='item.completed'){
   const begin=pending.get(item.id);
   if(begin&&Number.isFinite(at)&&at>=begin.start){calls.push({...begin,end:at,wallMs:at-begin.start});pending.delete(item.id);}
  }
 }
 let unionMs=0,right=-Infinity;
 for(const call of [...calls].sort((a,b)=>a.start-b.start)){
  unionMs+=Math.max(0,call.end-Math.max(call.start,right));right=Math.max(right,call.end);
 }
 const wallMs=Number.isFinite(start)&&Number.isFinite(end)?end-start:null;
 reports.push({id:task.id,phase:task.kind,status:task.status,wallMs,toolUnionMs:unionMs,outsideToolMs:wallMs===null?null:Math.max(0,wallMs-unionMs),unfinishedToolCalls:pending.size,calls:calls.map(({tool,wallMs})=>({tool,wallMs}))});
}
console.log(JSON.stringify(reports,null,2));
