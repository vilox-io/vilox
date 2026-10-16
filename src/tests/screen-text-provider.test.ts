import assert from 'node:assert/strict';
import test from 'node:test';
import {spawn} from 'node:child_process';
import {mkdtemp,mkdir,writeFile,readFile,rm} from 'node:fs/promises';
import {createHash} from 'node:crypto';
import {EventEmitter} from 'node:events';
import {PassThrough} from 'node:stream';
import path from 'node:path';
import os from 'node:os';
import {LocalScreenTextProvider,ScreenTextError,ScreenTextConfigSchema,encodePng,type ScreenTextRequest,type NativeSpawn,type NativeProcessOwnership,type LocalScreenTextOptions,type ScreenTextProcessOwnership} from '@vilox/device/integration';
const sha=(data:Buffer|string)=>createHash('sha256').update(data).digest('hex');
const config={provider:'apple-vision' as const,languages:['en-US'],recognitionLevel:'accurate' as const,revision:3,languageCorrection:false,minimumTextHeight:0};
const capture={deviceId:'offline-device',appId:'dev.vilox.demo',observationId:'offline-observation',captureStartedAt:'2026-10-14T13:16:18.749Z',captureEndedAt:'2026-10-14T13:16:19.163Z',imageSource:'device-screen' as const,logicalGeometry:{width:30,height:20},rotation:0 as const};
const png=encodePng(30,20,Buffer.alloc(30*20*4,255));
const request=():ScreenTextRequest=>({png,config,capture,deadline:Date.now()+5000});
const host={platform:'darwin',arch:'arm64',release:'27.0.0'};
async function fixture(run:(root:string,file:string)=>Promise<void>){
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-ocr-test-')),directory=path.join(root,'host-ocr/darwin-arm64');await mkdir(directory,{recursive:true});
 const file=path.join(directory,'vilox-screen-text'),bytes=Buffer.from('#!/bin/sh\nexit 0\n');await writeFile(file,bytes,{mode:0o755});
 const manifest={schema:1,kind:'vilox-host-screen-text',protocolVersion:1,provider:'apple-vision',platform:'darwin',arch:'arm64',minimumMacOS:'13.0',file:'vilox-screen-text',sha256:sha(bytes),bytes:bytes.length,architecture:'arm64',sourceFiles:{'host-ocr/main.swift':sha('test-fixture'),'scripts/build-host-ocr.mjs':sha('test-build-fixture')}};
 await writeFile(path.join(directory,'manifest.json'),JSON.stringify(manifest));
 const files=await Promise.all(['host-ocr/darwin-arm64/manifest.json','host-ocr/darwin-arm64/vilox-screen-text'].map(async name=>{const data=await readFile(path.join(root,name));return{path:name,bytes:data.length,sha256:sha(data)};}));
 await writeFile(path.join(root,'inventory.json'),JSON.stringify({schema:1,kind:'vilox-native-assets',files}));try{await run(root,file);}finally{await rm(root,{recursive:true,force:true});}
}
function fake(extra='',delay=0):NativeSpawn{return(_file,_args,options)=>spawn(process.execPath,['-e',`const crypto=require('node:crypto');let input='';process.stdin.on('data',b=>input+=b);process.stdin.on('end',()=>{const i=JSON.parse(input);const p=Buffer.from(i.pngBase64,'base64');let r={protocolVersion:1,status:'completed',hostVersion:'27.0.0',revision:i.config.revision,config:i.config,imageHash:crypto.createHash('sha256').update(p).digest('hex'),pixelWidth:p.readUInt32BE(16),pixelHeight:p.readUInt32BE(20),lines:[{text:'Brand',confidence:0.9,geometry:'full',readonlyOnly:false,rawBounds:{x:1,y:2,width:10,height:5},bounds:{x:1,y:2,width:10,height:5}}]};${extra};setTimeout(()=>{process.stdout.write(typeof r==='string'?r:JSON.stringify(r));},${delay});});`],options);}
function ownership(){const records=new Map<string,any>(),cleanups:Array<()=>Promise<void>>=[];const owned:ScreenTextProcessOwnership={sessionId:'offline-ocr',store:{file:(...parts)=>parts.join('/'),put:async(kind,key,value)=>{records.set(kind+':'+key,structuredClone(value));},get:async()=>{throw Error('unused');}},retainProcess:async(_id,cleanup)=>{cleanups.push(cleanup);}};return{owned,records,cleanups};}
function ocrProvider(options:LocalScreenTextOptions={}){return new LocalScreenTextProvider({ownership:ownership().owned,...options});}
test('screen text preserves separate identity and top-left pixel geometry',async()=>fixture(async root=>{
 const provider=ocrProvider({assetsRoot:root,host,spawn:fake()}),result=await provider.recognize(request());assert.equal(result.status,'completed');assert.equal(result.scope,'screen_text');assert.equal(result.lines[0]!.text,'Brand');assert.deepEqual(result.lines[0]!.bounds,{x:1,y:2,width:10,height:5});assert.equal(result.imageHash,sha(png));assert.ok(result.assetsDigest);assert.equal('elements' in result,false);assert.equal('treeComplete' in result,false);
 const second=await provider.recognize({...request(),config:{...config,languageCorrection:true}});assert.notEqual(second.configHash,result.configHash);
}));
test('invalid capture/config/image rejects safely before spawn',async()=>{
 let starts=0;const provider=ocrProvider({host,spawn:(...args)=>{starts++;return fake()(...args);}});
 for(const bad of [{...request(),capture:{...capture,imageSource:'context-only'}},{...request(),capture:{...capture,captureEndedAt:'2020-01-01T00:00:00Z'}},{...request(),config:{...config,languages:[]}},{...request(),png:Buffer.from('not png')},{...request(),deadline:Infinity}])await assert.rejects(provider.recognize(bad as any),error=>error instanceof ScreenTextError&&!error.message.includes('not png'));
 assert.equal(starts,0);assert.equal(ScreenTextConfigSchema.safeParse({...config,extra:true}).success,false);
});
test('unsupported host and invalid asset never spawn',async()=>{
 let starts=0;const spawnChild:NativeSpawn=(...args)=>{starts++;return fake()(...args);};
 assert.equal((await ocrProvider({host:{...host,platform:'linux'},spawn:spawnChild}).recognize(request())).issue?.code,'SCREEN_TEXT_HOST_UNSUPPORTED');assert.equal((await ocrProvider({host,assetsRoot:'/nonexistent-vilox-ocr-fixture',spawn:spawnChild}).recognize(request())).issue?.code,'SCREEN_TEXT_ASSET_INVALID');assert.equal((await ocrProvider({host:{...host,release:'21.0.0'},spawn:spawnChild}).recognize(request())).issue?.code,'SCREEN_TEXT_OS_UNSUPPORTED');assert.equal(starts,0);
});
test('malformed, nonfinite, out-of-frame and false-identity output is rejected',async()=>fixture(async root=>{
 for(const code of ["r.imageHash='0'.repeat(64)","r.pixelWidth++","r.config.languages=['fr-FR']","r.revision++","r.lines[0].bounds.x=29","r.lines[0].bounds.y=-1","r.lines[0].confidence=2","r.lines[0].rawBounds.x=-31","r.lines[0].rawBounds.width=61","r.lines[0].rawBounds.x=30","r.lines[0].readonlyOnly=true","r.lines[0].geometry='clipped-to-image'","r.lines[0].bounds.width=Infinity","r.extra=true","r='{invalid'","r=JSON.stringify(r)+JSON.stringify(r)","r.lines=Array(2049).fill(r.lines[0])"]){const result=await ocrProvider({host,assetsRoot:root,spawn:fake(code)}).recognize(request());assert.equal(result.status,'failed',code);assert.equal(result.lines.length,0,code);assert.ok(result.issue?.nextAction,code);}
}));
test('edge intersection is explicit readonly evidence and forged clipping is rejected',async()=>fixture(async root=>{
 const setup="r.lines[0].rawBounds={x:-0.25,y:2,width:10,height:5};r.lines[0].bounds={x:0,y:2,width:9.75,height:5};r.lines[0].geometry='clipped-to-image';r.lines[0].readonlyOnly=true";
 const result=await ocrProvider({host,assetsRoot:root,spawn:fake(setup)}).recognize(request());assert.equal(result.status,'completed');assert.equal(result.lines[0]!.rawBounds.x,-0.25);assert.equal(result.lines[0]!.bounds.x,0);assert.equal(result.lines[0]!.readonlyOnly,true);
 for(const forged of ["r.lines[0].geometry='full'","r.lines[0].readonlyOnly=false","r.lines[0].bounds.width=10","r.lines[0].rawBounds.x=-20"]){const bad=await ocrProvider({host,assetsRoot:root,spawn:fake(setup+';'+forged)}).recognize(request());assert.equal(bad.status,'failed');assert.equal(bad.lines.length,0);}
}));
test('limits and unsupported revision/language return safe actionable issues',async()=>fixture(async root=>{
 for(const [code,expected] of [["r='x'.repeat(1024*1024+1)",'SCREEN_TEXT_OUTPUT_LIMIT'],["process.stderr.write('x'.repeat(16385))",'SCREEN_TEXT_STDERR_LIMIT'],["r={protocolVersion:1,status:'failed',code:'LANGUAGE_UNSUPPORTED'}",'LANGUAGE_UNSUPPORTED'],["r={protocolVersion:1,status:'failed',code:'REVISION_UNSUPPORTED'}",'REVISION_UNSUPPORTED']] as const){const result=await ocrProvider({host,assetsRoot:root,spawn:fake(code)}).recognize(request());assert.equal(result.issue?.code,expected);assert.equal(result.lines.length,0);}
}));
test('cancel/deadline confirm original child close and journal omits PNG/text',async()=>fixture(async root=>{
 for(const mode of ['cancel','deadline']){const ledger=ownership(),controller=new AbortController();let child:any;const injected:NativeSpawn=(...args)=>{child=fake('',10000)(...args);return child;};const operation=ocrProvider({host,assetsRoot:root,spawn:injected,ownership:ledger.owned,cleanupGraceMs:50}).recognize({...request(),signal:controller.signal,deadline:Date.now()+(mode==='deadline'?200:5000)});if(mode==='cancel')setTimeout(()=>controller.abort(),100);const result=await operation;assert.equal(result.issue?.code,mode==='cancel'?'SCREEN_TEXT_CANCELLED':'SCREEN_TEXT_DEADLINE');assert.notEqual(child.signalCode,null);assert.equal([...ledger.records.values()].every(row=>row.state==='closed'),true);const saved=JSON.stringify([...ledger.records.values()]);assert.equal(saved.includes(png.toString('base64')),false);assert.equal(saved.includes('Brand'),false);assert.equal(saved.includes('pngBase64'),false);}
}));
test('pre-spawn cancellation and expired requests dispatch nothing',async()=>fixture(async root=>{
 let starts=0;const controller=new AbortController();controller.abort();const provider=ocrProvider({host,assetsRoot:root,spawn:(...args)=>{starts++;return fake()(...args);}});assert.equal((await provider.recognize({...request(),signal:controller.signal})).issue?.code,'SCREEN_TEXT_CANCELLED');assert.equal((await provider.recognize({...request(),deadline:Date.now()-1})).issue?.code,'SCREEN_TEXT_DEADLINE');assert.equal(starts,0);
}));
test('unconfirmed close retains ownership and no text escapes',async()=>fixture(async root=>{
 const ledger=ownership();let retained:any,starts=0;const broken:NativeSpawn=()=>{starts++;const child=new EventEmitter() as any;Object.assign(child,{pid:undefined,exitCode:null,signalCode:null,stdin:new PassThrough(),stdout:new PassThrough(),stderr:new PassThrough(),kill:()=>true});retained=child;queueMicrotask(()=>child.emit('spawn'));return child;};
 const result=await ocrProvider({host,assetsRoot:root,spawn:broken,ownership:ledger.owned,cleanupGraceMs:5}).recognize({...request(),deadline:Date.now()+100});assert.equal(result.issue?.code,'SCREEN_TEXT_CLEANUP_UNCONFIRMED');assert.equal(result.issue?.stage,'cleanup');assert.equal(result.lines.length,0);assert.equal([...ledger.records.values()].some(row=>row.state!=='closed'),true);assert.equal(starts,1);retained.kill=()=>{retained.exitCode=0;queueMicrotask(()=>retained.emit('close',0));return true;};await ledger.cleanups[0]!();assert.equal(starts,1);assert.equal([...ledger.records.values()].every(row=>row.state==='closed'),true);
}));
test('post-spawn helper file mutation invalidates successful result',async()=>fixture(async(root,file)=>{
 const injected:NativeSpawn=(...args)=>{const child=fake('',100)(...args);void writeFile(file,'#!/bin/sh\nexit 2\n');return child;};const result=await ocrProvider({host,assetsRoot:root,spawn:injected}).recognize(request());assert.equal(result.issue?.code,'SCREEN_TEXT_ASSET_CHANGED');assert.equal(result.lines.length,0);
}));
test('real Apple Vision recognizes historical row74 PNG as offline visual evidence',{skip:!process.env.VILOX_OCR_TEST_ASSETS||!process.env.VILOX_OCR_TEST_IMAGE},async()=>{
 const image=await readFile(process.env.VILOX_OCR_TEST_IMAGE!),result=await ocrProvider({assetsRoot:process.env.VILOX_OCR_TEST_ASSETS}).recognize({...request(),png:image,config:{...config,languages:['zh-Hans','en-US']},capture:{...capture,logicalGeometry:{width:1080,height:2400}},deadline:Date.now()+30000});assert.equal(sha(image),'99784e21a9778e47b7680135506d1a95565b6ebdcad4a6cda5dcc676882cf56f');assert.equal(result.status,'completed',JSON.stringify(result.issue));assert.equal(result.pixelWidth,1080);assert.equal(result.pixelHeight,2400);assert.ok(result.lines.some(line=>line.text.includes('品牌')));if(process.env.VILOX_OCR_TEST_RESULT)await writeFile(process.env.VILOX_OCR_TEST_RESULT,JSON.stringify(result,null,2)+'\n');
});

test('helper replacement between durable intent and spawn is rejected without dispatch',async()=>fixture(async(root,file)=>{
 const ledger=ownership(),put=ledger.owned.store.put;let starts=0;
 ledger.owned.store.put=async(kind,key,value)=>{await put(kind,key,value);if((value as any).state==='starting')await writeFile(file,'#!/bin/sh\nexit 3\n');};
 const result=await ocrProvider({host,assetsRoot:root,ownership:ledger.owned,spawn:(...args)=>{starts++;return fake()(...args);}}).recognize(request());assert.equal(result.status,'failed');assert.equal(starts,0);assert.equal([...ledger.records.values()].every(row=>row.state==='closed'),true);
}));
test('result arriving within budget is rejected if durable cleanup exceeds deadline',async()=>fixture(async root=>{
 const ledger=ownership(),put=ledger.owned.store.put;ledger.owned.store.put=async(kind,key,value)=>{if((value as any).state==='closed')await new Promise(resolve=>setTimeout(resolve,1600));await put(kind,key,value);};
 const result=await ocrProvider({host,assetsRoot:root,ownership:ledger.owned,spawn:fake()}).recognize({...request(),deadline:Date.now()+1500});assert.equal(result.status,'failed');assert.equal(result.issue?.code,'SCREEN_TEXT_LATE_RESULT');assert.equal(result.lines.length,0);assert.equal([...ledger.records.values()].every(row=>row.state==='closed'),true);
}));
test('real provider distinguishes blank, duplicate, Chinese and English pixels with y conversion',{skip:!process.env.VILOX_OCR_TEST_ASSETS||!process.env.VILOX_OCR_TEST_FIXTURES},async()=>{
 const provider=ocrProvider({assetsRoot:process.env.VILOX_OCR_TEST_ASSETS});
 for(const name of ['english','duplicate','chinese','blank']){const image=await readFile(path.join(process.env.VILOX_OCR_TEST_FIXTURES!,name+'.png')),result=await provider.recognize({...request(),png:image,config:{...config,languages:['zh-Hans','en-US']},capture:{...capture,logicalGeometry:{width:800,height:480}},deadline:Date.now()+30000});assert.equal(result.status,'completed',JSON.stringify(result.issue));
 if(name==='blank')assert.equal(result.lines.length,0);if(name==='chinese')assert.ok(result.lines.some(line=>line.text.includes('品牌')));if(name==='english'){const brand=result.lines.find(line=>line.text==='Brand');assert.ok(brand);assert.ok(brand.bounds.y>20&&brand.bounds.y<150,'top-left y conversion');}if(name==='duplicate')assert.equal(result.lines.filter(line=>line.text==='Brand').length,2);}
});

test('formal OCR requires explicit ownership; unsupported host can still report capability',async()=>fixture(async root=>{
 let starts=0;const spawnChild:NativeSpawn=(...args)=>{starts++;return fake()(...args);};
 const required=await new LocalScreenTextProvider({host,assetsRoot:root,spawn:spawnChild}).recognize(request());assert.equal(required.issue?.code,'SCREEN_TEXT_OWNERSHIP_REQUIRED');assert.equal(required.status,'failed');assert.equal(required.lines.length,0);
 const unavailable=await new LocalScreenTextProvider({host:{...host,platform:'linux'},spawn:spawnChild}).recognize(request());assert.equal(unavailable.status,'unavailable');assert.equal(unavailable.issue?.code,'SCREEN_TEXT_HOST_UNSUPPORTED');const other=ownership().owned;other.deviceId='another-device';assert.equal((await new LocalScreenTextProvider({host,assetsRoot:root,spawn:spawnChild,ownership:other}).recognize(request())).issue?.code,'SCREEN_TEXT_OWNERSHIP_MISMATCH');assert.equal(starts,0);
}));

test('store-only or invalid retention owners cannot spawn host OCR',async()=>fixture(async root=>{
 let starts=0;const spawnChild:NativeSpawn=(...args)=>{starts++;return fake()(...args);};
 for(const retainProcess of [undefined,null,1]){const owner={...ownership().owned,retainProcess};const result=await new LocalScreenTextProvider({host,assetsRoot:root,spawn:spawnChild,ownership:owner as any}).recognize(request());assert.equal(result.issue?.code,'SCREEN_TEXT_RETENTION_REQUIRED');assert.equal(result.lines.length,0);}assert.equal(starts,0);
}));
test('failed cleanup registration preserves its original callback and has zero spawn',async()=>fixture(async root=>{
 const ledger=ownership();let starts=0;ledger.owned.retainProcess=async(_reference,cleanup)=>{ledger.cleanups.push(cleanup);throw Error('registration refused');};
 const result=await ocrProvider({host,assetsRoot:root,ownership:ledger.owned,spawn:(...args)=>{starts++;return fake()(...args);}}).recognize(request());assert.equal(result.status,'failed');assert.equal(starts,0);assert.equal(ledger.cleanups.length,1);assert.equal([...ledger.records.values()].every(record=>record.state==='closed'),true);await ledger.cleanups[0]!();assert.equal([...ledger.records.values()].every(record=>record.state==='closed'),true);
}));
test('wall clock rollback cannot accept a result after the monotonic cleanup deadline',async()=>fixture(async root=>{
 const ledger=ownership(),put=ledger.owned.store.put,wall=Date.now;let rolledBack=false;
 ledger.owned.store.put=async(kind,key,value)=>{if((value as any).state==='closed'){Date.now=()=>wall()-60000;rolledBack=true;await new Promise(resolve=>setTimeout(resolve,1600));}await put(kind,key,value);};
 try{const result=await ocrProvider({host,assetsRoot:root,ownership:ledger.owned,spawn:fake()}).recognize({...request(),deadline:wall()+1500});assert.equal(rolledBack,true);assert.equal(result.status,'failed');assert.equal(result.issue?.code,'SCREEN_TEXT_LATE_RESULT');assert.equal(result.lines.length,0);assert.ok(result.timings.totalMs>=1500);assert.equal([...ledger.records.values()].every(record=>record.state==='closed'),true);}finally{Date.now=wall;}
}));
test('wall rollback during retained startup cannot create a child after original budget',async()=>fixture(async root=>{
 const ledger=ownership(),wall=Date.now;let starts=0;
 ledger.owned.retainProcess=async(_reference,cleanup)=>{ledger.cleanups.push(cleanup);Date.now=()=>wall()-60000;await new Promise(resolve=>setTimeout(resolve,120));};
 try{const result=await ocrProvider({host,assetsRoot:root,ownership:ledger.owned,spawn:(...args)=>{starts++;return fake()(...args);}}).recognize({...request(),deadline:wall()+100});assert.equal(result.status,'failed');assert.equal(result.issue?.code,'SCREEN_TEXT_DEADLINE');assert.equal(starts,0);assert.equal(ledger.cleanups.length,1);await ledger.cleanups[0]!();assert.equal([...ledger.records.values()].every(record=>record.state==='closed'),true);}finally{Date.now=wall;}
}));
