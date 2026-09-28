#!/usr/bin/env node
import {parseArgs} from 'node:util';
import {writeFile} from 'node:fs/promises';
import {DeviceClient} from '../packages/device/dist/client.js';
import {id} from '../packages/device/dist/identity.js';
const {values}=parseArgs({options:{home:{type:'string'},session:{type:'string'},count:{type:'string',default:'100'},output:{type:'string'},label:{type:'string'}}});
if(!values.home||!values.session||!values.output||!values.label)throw Error('Requires --home --session --output --label; reads an existing owned session only');
const count=Number(values.count);if(!Number.isSafeInteger(count)||count<1||count>10000)throw Error('count must be 1..10000');
const client=new DeviceClient(values.home),attempts=[];
try{
 const sessions=await client.call('sessions'),session=sessions.find(s=>s.id===values.session&&s.active);
 if(!session)throw Error('Session must already be active; this benchmark does not launch or install anything');
 for(let i=0;i<count;i++){
  const started=performance.now();
  try{
   const receipt=await client.call('snapshot',{sessionId:values.session,requestId:id('benchmark'),input:{screenshot:false,compact:false,maxElements:3000}});
   const observation=receipt.result;
   attempts.push({index:i,durationMs:performance.now()-started,status:receipt.status,source:observation?.source,scope:observation?.treeScope,complete:observation?.treeComplete,omitted:observation?.omittedElements,nodes:observation?.totalElements,observationId:observation?.id,error:receipt.error});
  }catch(error){attempts.push({index:i,durationMs:performance.now()-started,status:'error',error:String(error)});break;}
 }
 const times=attempts.map(x=>x.durationMs).sort((a,b)=>a-b),percentile=q=>times[Math.max(0,Math.ceil(q*times.length)-1)];
 const result={label:values.label,device:session.device,sessionId:values.session,requested:count,attempted:attempts.length,successful:attempts.filter(x=>x.status==='completed'&&!x.error).length,p50Ms:percentile(.5),p95Ms:percentile(.95),timing:'external host monotonic clock around RPC; includes failed attempts; warm existing session; no screenshot',comparable:attempts.length>=100&&attempts.every(x=>x.status==='completed'&&x.complete&&x.omitted===0)&&new Set(attempts.map(x=>x.scope)).size===1,attempts};
 await writeFile(values.output,JSON.stringify(result,null,2)+'\n',{flag:'wx',mode:0o600});console.log(JSON.stringify({...result,attempts:undefined}));
}finally{client.close();}
