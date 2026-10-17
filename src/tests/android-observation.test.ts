import assert from 'node:assert/strict';
import test from 'node:test';
import {createServer} from 'node:net';
import {AndroidDriver,AndroidTreeReader,collectObservation,SUPPORTED_COLLECTOR_REVISION,type ObservationOptions} from '@vilox/device/integration';
import {CheckSchema,VerdictEngine,WrightCorePolicy} from '@vilox/wright';
import type {Observation} from '@vilox/device/protocol';

const appId='dev.vilox.demo',requestId='snapshot-request';
const missing={code:'CHILD_NODE_MISSING',path:'w9/0/4',childIndex:3,count:1};
const hierarchy=[{nodeId:'w9',windowId:9,package:appId,class:'Root',bounds:[0,0,100,100],children:[{nodeId:'w9/0',package:appId,class:'Text',text:'query',bounds:[0,0,100,20],enabled:true,'visible-to-user':true,children:[]}]}];
const snapshot=(extra:Record<string,unknown>={})=>({ok:true,protocol:1,requestId,collectorRevision:SUPPORTED_COLLECTOR_REVISION,collector:'artemis',busy:false,appId,activeWindowId:9,snapshotId:'helper:1',capturedAtMs:Date.now(),screen:{width:100,height:100,rotation:0},hierarchy,treeScope:'all-interactive-windows',treeComplete:false,incomplete:true,truncated:false,incompleteReasons:[missing],...extra});
async function withReader(value:Record<string,unknown>,work:(reader:AndroidTreeReader,commands:string[],requests:Record<string,unknown>[])=>Promise<void>){
 const commands:string[]=[],requests:Record<string,unknown>[]=[],instance='native-collector';
 const server=createServer(socket=>{let input=Buffer.alloc(0);socket.on('data',chunk=>{
  input=Buffer.concat([input,Buffer.from(chunk)]);if(input.length<4||input.length<input.readUInt32BE(0)+4)return;
  const request=JSON.parse(input.toString('utf8',4)) as Record<string,unknown>&{command:string};commands.push(request.command);requests.push(request);
  const response=request.command==='health'?{ok:true,connected:true,busy:false,screenshotBackend:'accessibility',phase:'idle'}:value;
  const body=Buffer.from(JSON.stringify({...response,protocol:1,collectorRevision:SUPPORTED_COLLECTOR_REVISION,instance,requestId:request.requestId})),header=Buffer.alloc(4);header.writeUInt32BE(body.length);socket.end(Buffer.concat([header,body]));
 });});
 await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));const address=server.address();assert.ok(address&&typeof address!=='string');
 const reader=new AndroidTreeReader({adb:async()=>Buffer.from(String(address.port)),shell:async args=>Buffer.from(args[0]==='pm'?'package:dev.vilox.helper':'dev.vilox.helper/.TreeService')},'device');
 try{await work(reader,commands,requests);}finally{await reader.close();await new Promise<void>((resolve,reject)=>server.close(error=>error?reject(error):resolve()));}
}
function observe(tree:Awaited<ReturnType<AndroidTreeReader['read']>>):Observation{
 return{id:'obs',deviceId:'device',appId,at:new Date().toISOString(),width:100,height:100,tree:tree.raw,treeFormat:tree.format,treeSource:tree.source,deviceSnapshotId:tree.deviceState?.snapshotId,deviceCapturedAtMs:tree.deviceState?.capturedAtMs,treeComplete:tree.treeComplete,treeScope:tree.treeScope,warnings:tree.warnings,elements:tree.elements??[]};
}
const allTreeOptions:ObservationOptions={request:{tree:{scope:'all-windows',completeness:'complete'},image:'none'}};
const activeTreeOptions:ObservationOptions={screenshot:false,tree:true};
async function collectFromReader(reader:AndroidTreeReader,options:ObservationOptions=allTreeOptions){
 return collectObservation(options,async normalized=>observe(await reader.read({includeInvisible:normalized.completeTree===true})));
}
const check=CheckSchema.parse({id:'unique',kind:'ui_locator',description:'Exactly one current query',elementSelector:{text:'query'},locatorProperty:'count',operator:'equals',expected:1,timeoutMs:0});
const zeroCheck=CheckSchema.parse({...check,id:'absent',description:'No current query',expected:0});
const engine=new VerdictEngine(new WrightCorePolicy());

test('Android preparation validates the collector without depending on the previous moving window',async()=>{
 await withReader({ok:false,code:'STALE_ACTIVE_ROOT',phase:'fresh-root'},async(reader,commands)=>{
  const driver=new AndroidDriver({id:'device',name:'Device',platform:'android',kind:'physical',status:'device'});
  (driver as any).treeReader=reader;
  (driver as any).screenState=async()=>({locked:false});
  driver.shell=async args=>{assert.deepEqual(args,['am','get-current-user']);return Buffer.from('0');};
  await driver.prepare();
  assert.equal(commands.includes('snapshot'),false,'Old foreground evidence is acquired only after launch, under its assertion budget');
  const health=reader.health.bind(reader);reader.health=async()=>({...await health(),busy:true});
  await assert.rejects(driver.prepare(),/collection is still unsettled/);
  (driver as any).screenState=async()=>({locked:true});
  await assert.rejects(driver.prepare(),/锁屏/);
  assert.equal(commands.includes('snapshot'),false);
 });
});

test('explicit UIAutomator fallback returns partial evidence and never claims helper completeness',async()=>{
 const commands:string[]=[];const xml='<hierarchy rotation="0"><node class="android.widget.FrameLayout" package="dev.vilox.demo" bounds="[0,0][100,100]" visible-to-user="true"><node class="android.widget.TextView" package="dev.vilox.demo" text="Fallback" bounds="[0,0][100,20]" visible-to-user="true"/></node></hierarchy>';
 const reader=new AndroidTreeReader({adb:async()=>Buffer.from(''),shell:async args=>{commands.push(args.join(' '));if(args[0]==='cat')return Buffer.from(xml);return Buffer.from('UI hierarchy dumped to: '+args.at(-1));}},'device');
 try{const tree=await reader.readUiautomator();assert.equal(tree.source,'uiautomator-fallback');assert.equal(tree.treeComplete,false);assert.equal(tree.treeScope,'uiautomator-fallback');assert.equal(tree.elements?.[1]?.text,'Fallback');assert.ok(tree.warnings[0]?.includes('Explicit UIAutomator fallback'));assert.ok(commands.some(command=>command.startsWith('uiautomator dump')));assert.ok(commands.some(command=>command.startsWith('rm -f /data/local/tmp/vilox-ui-')));}finally{await reader.close();}
});

test('a partial native tree stays inconclusive after normalization and exposes its missing-node reason',async()=>{
 await withReader(snapshot({treeScope:'all-unfiltered-windows'}),async(reader,commands,requests)=>{
  const observation=await collectFromReader(reader),result=engine.evaluate(check,observation,undefined),nativeRequest=requests.find(request=>request.command==='snapshot');
  assert.equal(observation.treeComplete,false);assert.equal(observation.coverage?.tree.complete,false);assert.equal(result.verdict,'inconclusive');assert.equal(result.actual,1);
  assert.match(result.reason!,/CHILD_NODE_MISSING at w9\/0\/4 child 3/);
  assert.equal(commands.filter(c=>c==='snapshot').length,1);assert.ok(!commands.includes('action'));
  assert.deepEqual(nativeRequest&&{includeInvisible:nativeRequest.includeInvisible,scope:nativeRequest.scope},{includeInvisible:true,scope:'all'});
  assert.equal(engine.evaluate({...check,operator:'gte'},observation,undefined).verdict,'passed');
 });
});

test('a complete unfiltered Android tree survives normalization and proves an exact zero count',async()=>{
 const noQuery=[{nodeId:'w9',windowId:9,package:appId,class:'Root',bounds:[0,0,100,100],children:[]}];
 await withReader(snapshot({hierarchy:noQuery,treeScope:'all-unfiltered-windows',treeComplete:true,incomplete:false,truncated:false,incompleteReasons:[]}),async(reader,commands,requests)=>{
  const observation=await collectFromReader(reader),result=engine.evaluate(zeroCheck,observation,undefined),nativeRequest=requests.find(request=>request.command==='snapshot');
  assert.equal(observation.treeComplete,true);assert.equal(observation.treeScope,'all-unfiltered-windows');assert.equal(observation.coverage?.tree.complete,true);
  assert.equal(result.verdict,'passed');assert.equal(result.actual,0);
  assert.deepEqual(nativeRequest&&{includeInvisible:nativeRequest.includeInvisible,scope:nativeRequest.scope},{includeInvisible:true,scope:'all'});
  assert.equal(commands.filter(c=>c==='snapshot').length,1);assert.ok(!commands.includes('action'));
 });
});

test('a recovered full snapshot retains discarded-attempt metadata and uses only the selected tree for exact counts',async()=>{
 const attempts=[{incomplete:true,truncated:false,eventRevisionBefore:61785,eventRevisionAfter:61786,incompleteReasons:[missing]},{incomplete:false,truncated:false,eventRevisionBefore:61786,eventRevisionAfter:61786,incompleteReasons:[]}];
 await withReader(snapshot({treeScope:'all-unfiltered-windows',treeComplete:true,incomplete:false,incompleteReasons:[],collectionAttempts:attempts}),async(reader,commands)=>{
  const observation=await collectFromReader(reader);assert.equal(observation.treeComplete,true);
  assert.deepEqual(JSON.parse(observation.tree).collectionAttempts,attempts);assert.deepEqual(observation.warnings,[]);
  assert.equal(engine.evaluate(check,observation,undefined).verdict,'passed');
  assert.equal(commands.filter(c=>c==='snapshot').length,1);assert.ok(!commands.includes('action'));
 });
});

test('native budget expiry preserves the last incomplete cause and never retries an action or snapshot on the host',async()=>{
 await withReader({ok:false,busy:false,error:'READ_TIMEOUT',failurePhase:'artemis-multi-window-tree',collectionAttempts:[{incomplete:true,truncated:false,incompleteReasons:[missing]}]},async(reader,commands)=>{
  await assert.rejects(reader.read({includeInvisible:true}),(error:Error)=>/READ_TIMEOUT/.test(error.message)&&/CHILD_NODE_MISSING/.test(error.message));
  assert.equal(commands.filter(c=>c==='snapshot').length,1);assert.ok(!commands.includes('action'));
 });
});

test('partial missing-node, truncated, and legacy interactive scopes cannot prove an exact zero count',async t=>{
 const noQuery=[{nodeId:'w9',windowId:9,package:appId,class:'Root',bounds:[0,0,100,100],children:[]}];
 const incompleteCases=[
  ['missing child',snapshot({hierarchy:noQuery,treeScope:'all-unfiltered-windows',treeComplete:false,incomplete:true,incompleteReasons:[missing]})],
  ['hard truncation',snapshot({hierarchy:noQuery,treeScope:'all-unfiltered-windows',treeComplete:false,incomplete:false,truncated:true,incompleteReasons:[]})],
  ['legacy filtered full scope',snapshot({hierarchy:noQuery,treeScope:'all-interactive-windows',treeComplete:true,incomplete:false,truncated:false,incompleteReasons:[]})],
  ['unknown native scope',snapshot({hierarchy:noQuery,treeScope:'future-unknown-scope',treeComplete:true,incomplete:false,truncated:false,incompleteReasons:[]})],
 ] as const;
 for(const [name,value] of incompleteCases)await t.test(name,async()=>{
  await withReader(value,async(reader,commands)=>{
   const observation=await collectFromReader(reader),result=engine.evaluate(zeroCheck,observation,undefined);
   assert.equal(observation.treeComplete,false);assert.equal(observation.coverage?.tree.complete,false);assert.equal(result.verdict,'inconclusive');assert.equal(result.actual,0);
   assert.equal(commands.filter(c=>c==='snapshot').length,1);assert.ok(!commands.includes('action'));
  });
 });
});

test('default active observation remains partial for exact zero counts and sends an active filtered request',async()=>{
 const noQuery=[{nodeId:'w9',windowId:9,package:appId,class:'Root',bounds:[0,0,100,100],children:[]}];
 await withReader(snapshot({hierarchy:noQuery,treeScope:'active-window-and-ime-with-occluders',treeComplete:true,incomplete:false,incompleteReasons:[]}),async(reader,commands,requests)=>{
  const observation=await collectFromReader(reader,activeTreeOptions),result=engine.evaluate(zeroCheck,observation,undefined),nativeRequest=requests.find(request=>request.command==='snapshot');
  assert.equal(observation.treeComplete,false);assert.equal(observation.coverage?.tree.complete,false);assert.equal(result.verdict,'inconclusive');assert.equal(result.actual,0);
  assert.deepEqual(observation.coverage?.request.tree,{scope:'active-window',completeness:'available'});
  assert.deepEqual(nativeRequest&&{includeInvisible:nativeRequest.includeInvisible,scope:nativeRequest.scope},{includeInvisible:false,scope:'active'});
  assert.equal(commands.filter(c=>c==='snapshot').length,1);assert.ok(!commands.includes('action'));
 });
});

test('active-only scope and contradictory completeness cannot become exact-count evidence',async()=>{
 const {validateViloxSnapshot}=await import('../../packages/device/dist/android-tree.js');
 assert.equal(validateViloxSnapshot(snapshot({treeScope:'active-window-and-ime-with-occluders',treeComplete:true,incomplete:false,incompleteReasons:[]}),requestId).treeComplete,false);
 assert.throws(()=>validateViloxSnapshot(snapshot({treeComplete:true}),requestId),/Contradictory/);
 await withReader(snapshot({truncated:true,treeScope:'all-unfiltered-windows'}),async reader=>{const observation=await collectFromReader(reader);assert.match(observation.warnings![0]!,/native collection limit/);assert.equal(engine.evaluate(check,observation,undefined).verdict,'inconclusive');});
});
