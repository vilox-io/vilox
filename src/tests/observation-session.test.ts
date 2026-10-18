import test from 'node:test';
import assert from 'node:assert/strict';
import {readFile,mkdtemp,rm,writeFile} from 'node:fs/promises';
import {createServer} from 'node:http';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import path from 'node:path';
import os from 'node:os';
import {Client} from '@modelcontextprotocol/sdk/client/index.js';
import {StdioClientTransport} from '@modelcontextprotocol/sdk/client/stdio.js';
import {runtimeIdentity} from '../runtime-identity.js';
import {Store} from '../store.js';
import {stripTypeScriptTypes} from 'node:module';
import {collectObservation,encodePng,ObservationSchema,ObservationUnavailableError,type Device,type Observation,type ScreenTextResult} from '@vilox/device/integration';
import {observeSession,ObservationSessionRequestSchema,ObservationSessionResultSchema,observationSessionSummary,bytesHash,screenTextConfigHash,type ObservationSessionRequest} from '@vilox/wright';
import {executionTimings} from '../report-trace.js';

const device:Device={id:'session-device',name:'Offline',platform:'android',status:'device',kind:'simulator'};
const config={provider:'apple-vision' as const,languages:['en-US'],recognitionLevel:'accurate' as const,revision:3,languageCorrection:false,minimumTextHeight:0};
const fast={...config,recognitionLevel:'fast' as const},png=encodePng(32,64,Buffer.alloc(32*64*4,255));
const request:ObservationSessionRequest={request:{tree:{scope:'app',completeness:'complete'},image:'screen'},screenText:[config,fast,config]};
function fixture(selected=device){
 let reads=0,calls=0;const seen:string[]=[],signal=new AbortController();
 const ports={device:selected,appId:'test.app',deadline:Date.now()+3000,signal:signal.signal,
  observe:async(input:any)=>{reads++;return collectObservation({request:input},async options=>{
   const now=new Date().toISOString();return{id:selected.id+'_'+reads,deviceId:selected.id,appId:'test.app',at:now,captureStartedAt:now,captureEndedAt:now,width:32,height:64,rotation:0,tree:options.tree?'{}':'',treeComplete:Boolean(options.tree),treeScope:options.tree?'all-unfiltered-windows':'not-requested',elements:[],screenshot:options.screenshot?png.toString('base64'):undefined,screenshotWidth:32,screenshotHeight:64};
  });},
  recognize:async(observation:Observation,current:ScreenTextResult['config'],_deadline:number)=>{
   calls++;seen.push(observation.id);
   const result:ScreenTextResult={protocolVersion:1,resultId:selected.id+'_text_'+calls,scope:'screen_text',source:'apple-vision',status:'completed',imageHash:bytesHash(png),configHash:screenTextConfigHash(current),config:current,capture:{deviceId:selected.id,appId:'test.app',observationId:observation.id,captureStartedAt:observation.captureStartedAt!,captureEndedAt:observation.captureEndedAt!,imageSource:'device-screen',logicalGeometry:{width:32,height:64},rotation:0},pixelWidth:32,pixelHeight:64,helperSha256:'a'.repeat(64),assetsDigest:'b'.repeat(64),host:{platform:'darwin',arch:'arm64',release:'fixture'},engine:{revision:3,hostVersion:'fixture'},lines:[],truncated:false,timings:{totalMs:1,validationMs:0,assetsMs:0,recognitionMs:1,cleanupMs:0},limitations:['Visual evidence only']};
   return{result,evidenceId:'event_'+calls};
  },
 };
 return{ports,signal,seen,reads:()=>reads,calls:()=>calls};
}

test('one native/image acquisition serves each distinct OCR configuration exactly once',async()=>{
 const f=fixture(),value=await observeSession(request,f.ports);
 assert.equal(f.reads(),1);assert.equal(f.calls(),2);assert.equal(value.acquisitions,1);assert.equal(value.reusedConfigs,1);assert.equal(value.status,'captured');assert.equal(value.observation.coverage!.image.alignment,'device-screen');
 assert.deepEqual(f.seen,[value.observationId,value.observationId]);assert.notEqual(value.screenText[0]!.result.resultId,value.screenText[1]!.result.resultId);assert.equal('targetId' in value,false);assert.equal('verdict' in value,false);
 assert.equal(ObservationSessionResultSchema.safeParse(value).success,true);
});
test('identical pixels never allow a later session to reuse a previous capture or recognition',async()=>{
 const f=fixture(),first=await observeSession(request,f.ports),second=await observeSession(request,f.ports);
 assert.notEqual(first.id,second.id);assert.notEqual(first.observationId,second.observationId);assert.equal(first.imageHash,second.imageHash);assert.equal(f.reads(),2);assert.equal(f.calls(),4);
 second.observation.appId='changed';assert.equal(first.observation.appId,'test.app');
});
test('native rotation provenance survives strict observation-session serialization and rejects another platform source',async()=>{
 for(const platform of ['ios','harmony'] as const){
  const f=fixture({...device,platform}),read=f.ports.observe,source=platform==='ios'?'ios-xctest-orientation':'harmony-window-orientation';
  f.ports.observe=async input=>({...await read(input),rotationSource:source});
  const value=await observeSession({request:{image:'screen'},screenText:[config]},f.ports),wire=JSON.parse(JSON.stringify(value));
  assert.equal(ObservationSessionResultSchema.parse(wire).observation.rotationSource,source);
  for(const invalid of [{rotationSource:'unmeasured'},{rotationSource:source,rotation:undefined},{rotationSource:source,rotation:0.25}])assert.equal(ObservationSchema.safeParse({...value.observation,...invalid}).success,false);
  wire.observation.rotationSource=platform==='ios'?'harmony-window-orientation':'ios-xctest-orientation';assert.equal(ObservationSessionResultSchema.safeParse(wire).success,false);
 }
});
test('native-only sessions support other platforms without pretending OCR is available',async()=>{
 for(const platform of ['ios','harmony'] as const){const f=fixture({...device,platform}),value=await observeSession({request:{tree:{scope:'app',completeness:'complete'},image:'none'}},f.ports);assert.equal(value.platform,platform);assert.equal(value.screenText.length,0);assert.equal(f.calls(),0);assert.equal(value.imageHash,undefined);}
});
test('partial native coverage is retained separately from usable screen pixels',async()=>{
 const f=fixture(),read=f.ports.observe;f.ports.observe=async input=>{const value=await read(input);value.treeComplete=false;value.coverage!.tree.complete=false;value.coverage!.tree.state='partial';value.coverage!.satisfied=false;return value;};
 const value=await observeSession(request,f.ports);assert.equal(value.status,'partial');assert.equal(value.observation.treeComplete,false);assert.equal(value.screenText.length,2);
});
test('undeclared image sources, unbounded configs and empty observations reject before collection',async()=>{
 for(const value of [{request:{image:'context'},screenText:[config]},{request:{image:'none'}},{request:{image:'screen'},screenText:Array(5).fill(config)},{...request,cache:'forever'}]){const f=fixture();await assert.rejects(observeSession(value as any,f.ports));assert.equal(f.reads(),0);assert.equal(f.calls(),0);}
 assert.equal(ObservationSessionRequestSchema.safeParse({request:{image:'screen'}}).success,true);
});
test('device, App and declared collection mismatches stop before provider admission',async()=>{
 for(const mismatch of ['device','app','request'] as const){const f=fixture(),read=f.ports.observe;f.ports.observe=async input=>{const value=await read(input);if(mismatch==='request')value.coverage!.request={image:'context'};else{const key=mismatch==='device'?'deviceId':'appId';value[key]='foreign';value.coverage!.context[key]='foreign';}return value;};await assert.rejects(observeSession(request,f.ports),/changed|declared/);assert.equal(f.calls(),0);}
});
test('OCR capture, rotation, configuration and measured image geometry cannot drift inside a session',async()=>{
 for(const mutate of [(r:ScreenTextResult)=>r.capture.rotation=90,(r:ScreenTextResult)=>r.pixelWidth=64,(r:ScreenTextResult)=>r.capture.observationId='foreign',(r:ScreenTextResult)=>r.imageHash='d'.repeat(64),(r:ScreenTextResult)=>r.config=fast]){
  const f=fixture(),recognize=f.ports.recognize;f.ports.recognize=async(...args)=>{const read=await recognize(...args);mutate(read.result);return read;};await assert.rejects(observeSession(request,f.ports));assert.equal(f.calls(),1);
 }
});
test('typed provider failure retains a partial receipt and never admits remaining configurations',async()=>{
 const f=fixture(),recognize=f.ports.recognize;f.ports.recognize=async(...args)=>{const read=await recognize(...args);read.result.status='unavailable';read.result.issue={code:'UNAVAILABLE',stage:'host',nextAction:'Configure a supported host'};return read;};
 const value=await observeSession(request,f.ports);assert.equal(value.status,'partial');assert.equal(value.recognitions,1);assert.equal(f.calls(),1);assert.equal(value.screenText[0]!.result.issue!.code,'UNAVAILABLE');
});
test('a native source failure is preserved without retry, recovery or OCR',async()=>{
 const f=fixture(),error=new ObservationUnavailableError('Screen transition');let attempts=0;f.ports.observe=async()=>{attempts++;throw error;};await assert.rejects(observeSession(request,f.ports),e=>e===error);assert.equal(attempts,1);assert.equal(f.calls(),0);
});
test('expired or cancelled requests do not start a capture',async()=>{
 for(const cancelled of [false,true]){const f=fixture();if(cancelled)f.signal.abort(Error('cancelled'));else f.ports.deadline=Date.now()-1;await assert.rejects(observeSession(request,f.ports));assert.equal(f.reads(),0);assert.equal(f.calls(),0);}
});
test('cancellation waits for an admitted recognition and blocks its configuration suffix',async()=>{
 const f=fixture(),recognize=f.ports.recognize;let release!:()=>void,started!:()=>void;const began=new Promise<void>(resolve=>{started=resolve;}),gate=new Promise<void>(resolve=>{release=resolve;});
 f.ports.recognize=async(...args)=>{const value=await recognize(...args);started();await gate;return value;};
 let settled=false;const pending=observeSession(request,f.ports);void pending.catch(()=>{settled=true;});await began;f.signal.abort(Error('stop'));await Promise.resolve();assert.equal(settled,false);release();await assert.rejects(pending,/stop/);assert.equal(f.calls(),1);
});
test('over-budget recognition cannot return a captured receipt or launch another provider read',async()=>{
 const f=fixture(),recognize=f.ports.recognize;f.ports.deadline=Date.now()+40;f.ports.recognize=async(...args)=>{const value=await recognize(...args);await new Promise(resolve=>setTimeout(resolve,65));return value;};
 await assert.rejects(observeSession(request,f.ports),/budget/);assert.equal(f.calls(),1);
});
test('wire validation rejects forged reuse, omitted recognition, source and timing claims',async()=>{
 const value=await observeSession(request,fixture().ports);
 for(const mutate of [(r:any)=>r.reusedConfigs=3,(r:any)=>r.screenText=[],(r:any)=>r.screenText[0].result.pixelHeight=65,(r:any)=>r.observation.coverage.context.appId='foreign',(r:any)=>r.observation.rotation=1,(r:any)=>r.platform='ios',(r:any)=>r.request.request.image='aligned',(r:any)=>r.timings.totalMs=0,(r:any)=>r.imageHash='a'.repeat(64),(r:any)=>r.observation.elements=[{id:'fake'}]]){
  const changed=structuredClone(value);mutate(changed);assert.equal(ObservationSessionResultSchema.safeParse(changed).success,false);
 }
 assert.equal(ObservationSchema.safeParse({...value.observation,extra:true}).success,false);
});
test('independent device sessions do not share a global acquisition lock or results',async()=>{
 const a=fixture(),b=fixture({...device,id:'other-device'}),read=a.ports.observe;let release!:()=>void;const gate=new Promise<void>(resolve=>{release=resolve;});a.ports.observe=async input=>{await gate;return read(input);};
 const pending=observeSession(request,a.ports),ready=await observeSession(request,b.ports);assert.equal(ready.observation.deviceId,'other-device');release();assert.equal((await pending).observation.deviceId,device.id);assert.equal(a.calls(),2);assert.equal(b.calls(),2);
});
test('report timings and browser details preserve the session counts and ignore malformed or old events',async()=>{
 const value=await observeSession(request,fixture().ports),summary=observationSessionSummary(value),events=[{id:'session-event',ownerId:'fixture',at:new Date().toISOString(),type:'observation_session',data:{observationId:value.observationId,session:summary}}];
 assert.equal(executionTimings(events).details.length,2);assert.equal(executionTimings(events).overlap,true);
 const source=stripTypeScriptTypes(await readFile(new URL('../../web/src/session-diagnostic.ts',import.meta.url),'utf8')),{sessionDiagnostic}=await import('data:text/javascript;base64,'+Buffer.from(source).toString('base64'));
 assert.equal(sessionDiagnostic(events[0]).recognitions,2);assert.equal(sessionDiagnostic(events[0]).reusedConfigs,1);assert.equal(sessionDiagnostic({data:{}}),undefined);
 for(const change of [{recognitions:5},{reusedConfigs:-1},{acquisitions:2},{status:'passed'},{timings:{acquisitionMs:NaN,screenTextMs:0,totalMs:1}}])assert.equal(sessionDiagnostic({data:{session:{...summary,...change}}}),undefined);
});

test('native-only receipts reject forged completeness, image alignment and invalid original pixels',async()=>{
 const input:ObservationSessionRequest={request:{tree:{scope:'app',completeness:'complete'},image:'screen'}},value=await observeSession(input,fixture().ports);
 for(const mutate of [(r:any)=>{r.observation.coverage.satisfied=false;},(r:any)=>{r.observation.coverage.tree.state='not_requested';},(r:any)=>{r.observation.treeScope='active-window';r.observation.coverage.tree.nativeScope='active-window';},(r:any)=>{r.observation.coverage.image.alignment='native-tree';},(r:any)=>{r.observation.screenshotWidth=33;},(r:any)=>{r.observation.screenshot=Buffer.from('not PNG').toString('base64');r.imageHash=bytesHash(Buffer.from('not PNG'));}]){
  const changed=structuredClone(value);mutate(changed);assert.equal(ObservationSessionResultSchema.safeParse(changed).success,false);
 }
 const f=fixture(),read=f.ports.observe;f.ports.observe=async input=>{const o=await read(input);o.screenshot=Buffer.from('not PNG').toString('base64');return o;};await assert.rejects(observeSession(request,f.ports),/PNG/);assert.equal(f.calls(),0);
});
test('real CLI and MCP route bounded explicit snapshots and reject invalid requests before Service dispatch',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-snapshot-clients-')),store=new Store(root),buildId=await runtimeIdentity(),calls:{method:string;input:any}[]=[],exec=promisify(execFile),snapshot=await observeSession(request,fixture().ports);
 const server=createServer(async(req,res)=>{
  const chunks:Buffer[]=[];for await(const chunk of req)chunks.push(Buffer.from(chunk));const call=JSON.parse(Buffer.concat(chunks).toString());res.setHeader('Content-Type','application/json');
  if(call.method==='service.info'){res.end(JSON.stringify({product:{apiVersion:1},buildId}));return;}
  calls.push(call);res.end(JSON.stringify({sessionId:'existing-session',snapshot,readonly:true,outcomeUnknown:true,requiresObservation:true}));
 });
 await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));const port=(server.address() as {port:number}).port,cli=path.resolve('dist/cli.js'),client=new Client({name:'snapshot-clients',version:'1.0.0'});let connected=false;
 try{
  await store.init();await store.put('runtime','service',{url:'http://127.0.0.1:'+port,token:'isolated-snapshot-fixture-'.repeat(4)});
  const input={sessionId:'existing-session',timeoutMs:2000,observation:request},file=path.join(root,'snapshot.json');await writeFile(file,JSON.stringify(input));
  const output=await exec(process.execPath,[cli,'debug','snapshot','--home',root,'--file',file],{timeout:30000});assert.equal(JSON.parse(output.stdout).outcomeUnknown,true);assert.equal(calls[0]!.method,'debug.snapshot');
  const help=await exec(process.execPath,[cli,'--help'],{timeout:30000});assert.match(help.stdout,/debug snapshot/);
  await client.connect(new StdioClientTransport({command:process.execPath,args:[cli,'mcp','--home',root],stderr:'pipe'}));connected=true;
  const tool=(await client.listTools()).tools.find(t=>t.name==='vilox_snapshot');assert.ok(tool);assert.equal(tool.annotations?.readOnlyHint,true);
  assert.notEqual((await client.callTool({name:'vilox_snapshot',arguments:input})).isError,true);assert.equal(calls[1]!.method,'debug.snapshot');assert.deepEqual(calls[1]!.input,calls[0]!.input);
  const before=calls.length,invalid={...input,observation:{request:{image:'context'},screenText:[config]}};
  assert.equal((await client.callTool({name:'vilox_snapshot',arguments:invalid})).isError,true);
  await writeFile(file,JSON.stringify(invalid));await assert.rejects(exec(process.execPath,[cli,'debug','snapshot','--home',root,'--file',file],{timeout:30000}));assert.equal(calls.length,before);
  const missing={sessionId:input.sessionId,observation:request};assert.equal((await client.callTool({name:'vilox_snapshot',arguments:missing})).isError,true);assert.equal(calls.length,before);
 }finally{if(connected)await client.close();store.close();await new Promise<void>(resolve=>server.close(()=>resolve()));await rm(root,{recursive:true,force:true});}
});

test('context-only images remain reference evidence and missing native coverage cannot become captured',async()=>{
 const f=fixture(),value=await observeSession({request:{image:'context'}},f.ports);assert.equal(value.observation.coverage!.image.alignment,'context-only');assert.equal(value.recognitions,0);assert.equal(f.calls(),0);
 const read=f.ports.observe;f.ports.observe=async input=>{const o=await read(input);o.tree='';o.treeComplete=false;o.treeError='native tree unavailable';o.coverage!.tree.state='unavailable';o.coverage!.tree.complete=false;o.coverage!.satisfied=false;return o;};
 const unavailable=await observeSession({request:{tree:{scope:'app',completeness:'complete'},image:'none'}},f.ports);assert.equal(unavailable.status,'partial');assert.equal(unavailable.observation.coverage!.tree.state,'unavailable');
});

test('collection adapters cannot rewrite the declared request or add undeclared pixels',async()=>{
 const f=fixture(),read=f.ports.observe;f.ports.observe=async input=>{input.tree.scope='active-window';return read(input);};await assert.rejects(observeSession(request,f.ports),/declared/);assert.equal(f.calls(),0);
 const native=fixture(),readNative=native.ports.observe;native.ports.observe=async input=>{const o=await readNative(input);o.screenshot=png.toString('base64');return o;};await assert.rejects(observeSession({request:{tree:{scope:'app',completeness:'complete'},image:'none'}},native.ports),/pixels/);
});
