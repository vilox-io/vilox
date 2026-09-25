// Explicit development acceptance for the user-selected installed app.
// Not a general natural-language agent or a business regression suite.
import { Client } from '@modelcontextprotocol/sdk/client/index.js';
import { StdioClientTransport } from '@modelcontextprotocol/sdk/client/stdio.js';
import assert from 'node:assert/strict';
import { mkdir, writeFile } from 'node:fs/promises';

const client=new Client({name:'android-acceptance',version:'0.1.0'});
await client.connect(new StdioClientTransport({command:process.execPath,args:[process.cwd()+'/dist/cli.js','mcp']}));
const call=async(name,args={})=>{const r=await client.callTool({name,arguments:args});if(r.isError)throw new Error(r.content[0].text);return JSON.parse(r.content[0].text);};
let runId,finished=false;
try{
 const list=await call('mtest_devices');const device=list.find(d=>d.id==='10AC5710QH0014Q');assert.ok(device,'User-selected device is not connected');
 const session=await call('mtest_session_start',{projectId:'bilibili',device,checks:[
  {id:'search-visible',kind:'ui_text',description:'打开搜索入口后，页面出现搜索发现',target:'搜索发现',operator:'contains',expected:'搜索发现',phase:'after_step',stepIndex:0},
  {id:'app-foreground',kind:'foreground',description:'操作后仍在用户指定 App 中',target:'tv.danmaku.bili',expected:'tv.danmaku.bili',phase:'final'},
 ]});runId=session.run.id;console.log('Session',runId);
 let obs=session.observation;assert.equal(obs.appId,'tv.danmaku.bili');
 const targets=obs.elements.filter(e=>e.description.includes('打开搜索页'));
 assert.equal(targets.length,1,'Search target must be unambiguous');
 obs=await call('mtest_act',{runId,action:{type:'tap',observationId:obs.id,elementId:targets[0].id}});
 const check=await call('mtest_check',{runId,checkId:'search-visible'});console.log('Search checkpoint',check.verdict);assert.equal(check.verdict,'passed',check.reason);
 obs=await call('mtest_observe',{runId});
 obs=await call('mtest_act',{runId,action:{type:'back',observationId:obs.id}});
 assert.equal(obs.appId,'tv.danmaku.bili');
 obs=await call('mtest_act',{runId,action:{type:'swipe',observationId:obs.id,fromX:.5,fromY:.75,toX:.5,toY:.32,durationMs:450}});
 assert.equal(obs.appId,'tv.danmaku.bili');
 const result=await call('mtest_finish',{runId});finished=true;
 console.log('Final verdict',result.verdict);assert.equal(result.verdict,'passed');
 const report=await call('mtest_report',{runId});
 const videos=report.events.filter(e=>e.type==='capture_finished').flatMap(e=>e.data.files).filter(f=>f.endsWith('.mp4'));
 assert.ok(videos.length,'Real device recording was not recovered');
 await mkdir('artifacts',{recursive:true});await writeFile('artifacts/android-acceptance.json',JSON.stringify({runId,device:device.id,appId:'tv.danmaku.bili',checks:result.results,videoFiles:videos,scope:'Host-directed Android smoke, not autonomous model or AndroidWorld benchmark',at:new Date().toISOString()},null,2));
 console.log('Recorded video',videos[0]);
}finally{if(runId&&!finished)await call('mtest_finish',{runId}).catch(e=>console.error('Cleanup:',e.message));await client.close();}
