import test from 'node:test';import assert from 'node:assert/strict';
import {zipSync,strToU8} from 'fflate';
import {parseSource} from '../intake.js';import {CheckSchema,CaseSchema,type Observation} from '../contracts.js';import {evaluate} from '../oracles.js';import {checkWindow,windowFlows} from '../check-window.js';import {parseApkManifest} from '../app-builds.js';
test('Word preserves literal values, headings and embedded reference image provenance',()=>{
 const bytes=zipSync({'word/document.xml':strToU8('<w:document><w:body><w:p><w:pPr><w:pStyle w:val="heading"/></w:pPr><w:r><w:t>广告条件</w:t></w:r></w:p><w:p><w:r><w:t>001 &amp; 按钮居中</w:t><a:blip r:embed="img"/></w:r></w:p></w:body></w:document>'),'word/styles.xml':strToU8('<w:styles><w:style w:styleId="heading"><w:pPr><w:outlineLvl w:val="0"/></w:pPr></w:style></w:styles>'),'word/_rels/document.xml.rels':strToU8('<Relationships><Relationship Id="img" Target="media/ref.png"/><Relationship Id="remote" Target="https://example.invalid/private" TargetMode="External"/></Relationships>'),'word/media/ref.png':new Uint8Array([1,2,3])});
 const doc=parseSource('requirement.docx',bytes);assert.equal(doc.topics[1]!.text,'001 & 按钮居中');assert.deepEqual(doc.topics[1]!.path,['requirement.docx','广告条件','001 & 按钮居中']);assert.equal(doc.topics[1]!.image,'word/media/ref.png');assert.equal(Object.keys(doc.images).length,1);
});
test('geometry checks distinguish a misaligned target from unknown or duplicate controls',()=>{
 const check=CheckSchema.parse({id:'center',kind:'ui_geometry',description:'center the button',elementSelector:{resourceId:'button'},geometry:{relativeTo:{resourceId:'container'},relation:'centered_x',tolerancePx:2}});
 const base={description:'',text:'',className:'View',clickable:true,visible:true,enabled:true};const observation:Observation={id:'obs',deviceId:'d',at:'now',appId:'bili',width:100,height:100,tree:'',elements:[{...base,id:'a',resourceId:'button',bounds:[40,0,60,20]},{...base,id:'b',resourceId:'container',bounds:[0,0,100,30]}]};
 assert.equal(evaluate(check,observation,undefined).verdict,'passed');const moved=structuredClone(observation);moved.elements[0]!.bounds=[10,0,30,20];assert.equal(evaluate(check,moved,undefined).verdict,'failed');const duplicate=structuredClone(observation);duplicate.elements.push({...duplicate.elements[0]!,id:'c'});assert.equal(evaluate(check,duplicate,undefined).verdict,'inconclusive');
});
test('event observation windows require a passed anchor and do not include earlier events',()=>{
 const check=CheckSchema.parse({id:'after',kind:'network_count',description:'no repeated upload',expected:0,window:{afterCheckId:'ready',minDurationMs:5000}}),start='2026-09-27T00:00:00Z',events=[{id:'anchor',type:'check',at:'2026-09-27T00:00:01Z',data:{checkId:'ready',verdict:'passed'}}];
 assert.throws(()=>checkWindow(check,start,[]),/前置/);const window=checkWindow(check,start,events,Date.parse('2026-09-27T00:00:03Z'))!;assert.equal(window.remainingMs,3000);assert.equal(window.anchorId,'anchor');const flows:any[]=[{id:'before',startedAt:start},{id:'after',startedAt:'2026-09-27T00:00:02Z'}];assert.deepEqual(windowFlows(flows,window.start).map(f=>f.id),['after']);assert.throws(()=>windowFlows([{id:'x',startedAt:'invalid'} as any],window.start),/时间/);
});
test('a check window cannot anchor itself or a later checkpoint',()=>{
 const common={title:'case',goal:'case',id:'c',steps:['a','b'],checks:[{id:'first',kind:'network_count',description:'first',phase:'after_step',stepIndex:0,window:{afterCheckId:'second',minDurationMs:0}},{id:'second',kind:'foreground',description:'second',phase:'after_step',stepIndex:1}]};assert.throws(()=>CaseSchema.parse(common),/earlier/);
});
test('APK manifest identity is explicit and malformed output is refused',()=>{assert.deepEqual(parseApkManifest("package: name='tv.danmaku.bili' versionCode='9140000' versionName='9.14.0' platformBuildVersionName='36'"),{appId:'tv.danmaku.bili',versionCode:'9140000',versionName:'9.14.0'});assert.throws(()=>parseApkManifest('no manifest'),/身份/);});

test('planned ad checks bind their future scene identity without altering expected counts',async()=>{
 const {bindChecks}=await import('../check-bindings.js');const {createScenario}=await import('../scenarios.js');const {RuleSchema}=await import('../contracts.js');
 const check=CheckSchema.parse({id:'exposure',kind:'feed_ad_exposure',description:'one impression',ruleRef:'scenario',expected:{show:1}});
 const scene=createScenario('p','input',[RuleSchema.parse({id:'generated-later',host:'app.bilibili.com',path:'/x/v2/feed/index',method:'GET',body:{data:{items:[{ad_info:{creative_id:'42'}}]}}})]);
 const bound=bindChecks([check],scene)[0]!;assert.equal(bound.ruleId,'generated-later');assert.deepEqual(bound.expected,{show:1});assert.equal(check.ruleId,undefined);assert.equal(check.ruleRef,'scenario');
 assert.throws(()=>bindChecks([check]),/场景/);assert.throws(()=>bindChecks([check],{...scene,rules:[...scene.rules,{...scene.rules[0]!,id:'ambiguous'}]}),/唯一/);
 const event=CheckSchema.parse({id:'event',kind:'event_count',direction:'request',description:'current creative',target:'cm.bilibili.com/cm/api/fees/wise',expected:1,field:'/events',fieldRefs:[{into:'eventFilters',field:'/creative_id',fromRule:'app.bilibili.com/x/v2/feed/index',inputField:'/data/items/0/ad_info/creative_id',asString:true}]});
 assert.deepEqual(bindChecks([event],scene)[0]!.eventFilters,{'/creative_id':'42'});assert.equal(event.eventFilters,undefined);
 assert.throws(()=>bindChecks([{...event,eventFilters:{'/creative_id':'different fixed value'}}],scene),/不能覆盖/);
});

test('timed visual checks use observation time rather than delayed model completion',()=>{
 const check=CheckSchema.parse({id:'later',kind:'visual',description:'controls after five seconds',window:{afterCheckId:'ready',minDurationMs:5000}});
 const events=[{id:'anchor',type:'check',at:'2026-09-27T00:00:20Z',data:{checkId:'ready',verdict:'passed',observedAt:'2026-09-27T00:00:01Z'}}];
 const value=checkWindow(check,'2026-09-27T00:00:00Z',events,Date.parse('2026-09-27T00:00:21Z'))!;assert.equal(value.start,Date.parse('2026-09-27T00:00:01Z'));assert.equal(value.elapsedMs,20000);
});
test('timed video evidence refuses missing windows, gaps and recording epochs',async()=>{
 const {selectVideoWindow}=await import('../../packages/device/dist/video-hub.js');const start=Date.parse('2026-09-27T00:00:00Z');const frames=Array.from({length:28},(_,i)=>({image:Buffer.from('test'),at:new Date(start+i*200).toISOString(),mime:'image/jpeg',epoch:1}));
 assert.equal(selectVideoWindow(frames,start,start+5000).available,true);assert.equal(selectVideoWindow(frames.slice(10),start,start+5000).available,false);assert.equal(selectVideoWindow(frames.map((f,i)=>({...f,epoch:i>20?2:1})),start,start+5000).available,false);assert.equal(selectVideoWindow(frames.filter((_,i)=>i<3||i>15),start,start+5000).available,false);
});
