import assert from 'node:assert/strict';
import http from 'node:http';
import http2 from 'node:http2';
import tls from 'node:tls';
import {mkdir, readFile, writeFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {Store} from '../dist/store.js';
import {NetworkWorker} from '../dist/network.js';
import {Lab} from '../dist/lab.js';
import {ProjectSchema, RuleSchema} from '../dist/contracts.js';
import {createScenario} from '../dist/scenarios.js';
import {protocolQuery} from '../dist/protocol-query.js';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {adbPath} from '../packages/device/dist/index.js';

const repo=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const args=process.argv.slice(2),serial=args[1];
assert.ok(args.length===0 || (args.length===2&&args[0]==='--device'&&/^emulator-\d+$/.test(serial)), 'Optional --device must explicitly select an emulator');
const exec=promisify(execFile),adb=serial?await adbPath():undefined;
const adbCall=async args=>(await exec(adb,['-s',serial,...args],{timeout:20000,maxBuffer:2<<20})).stdout.trim();
if(serial)assert.equal(await adbCall(['shell','getprop','ro.kernel.qemu']),'1');
const output=path.resolve(repo,'../work/vela-enterprise-goal/lab-pb',`run-${Date.now()}-${process.pid}`);
await mkdir(output,{recursive:true,mode:0o700});
const store=new Store(path.join(output,'home'));await store.init();
const schemaPath=path.join(output,'fixture.proto');
await writeFile(schemaPath,'syntax="proto3";package fixture;message Request{int64 aid=1;}message Card{int64 id=1;string title=2;}message Response{string title=1;int64 count=2;string gateway=3;repeated Card cards=4;}service View{rpc Get(Request)returns(Response);}',{mode:0o600});
const project=ProjectSchema.parse({id:'bilibili',name:'Bilibili PB fixture',appId:'tv.danmaku.bili',schemaPath});
await store.put('projects',project.id,project);
const method='/fixture.View/Get', host='fixture.invalid', runId='fixture';
await store.put('runs',runId,{id:runId,projectId:project.id,status:'running'});
const report={scope:'Actual Lab, compiled Go worker and local HTTP plus TLS/H2 clients; no device, desktop UI or Bilibili business acceptance',checks:[],cleanupErrors:[]};
if(serial){report.device=serial;report.scope='Actual Lab, compiled Go worker and Android simulator isolated client; TLS trusts only the supplied test CA. No global CA/proxy change, desktop UI or Bilibili business acceptance';}
let remote,reversePort,originalReverse;
const check=(name)=>report.checks.push(name);
function varint(value){let n=BigInt(value);const b=[];do{let byte=Number(n&127n);n>>=7n;if(n)byte|=128;b.push(byte);}while(n);return Buffer.from(b);}
function field(number,value){const b=Buffer.from(value);return Buffer.concat([varint(number*8+2),varint(b.length),b]);}
function framed(payload){const header=Buffer.alloc(5);header.writeUInt32BE(payload.length,1);return Buffer.concat([header,payload]);}
const requestBody=framed(Buffer.concat([varint(8),varint(42)]));
let upstreamBody=framed(Buffer.concat([field(1,'original'),varint(16),varint('9223372036854775807'),field(3,'gateway untouched'),varint(19000*8),varint(73)]));
// Independent bounded wire reader, deliberately not the production protobuf codec.
function decode(wire){assert.equal(wire[0],0);assert.equal(wire.readUInt32BE(1),wire.length-5);let pos=5;const result={};
 const read=()=>{let n=0n,shift=0n;for(let i=0;i<10;i++){assert.ok(pos<wire.length);const b=wire[pos++];n|=BigInt(b&127)<<shift;if(!(b&128))return n;shift+=7n;}throw Error('invalid varint');};
 while(pos<wire.length){const tag=read(),key=String(tag>>3n);if((tag&7n)===0n)result[key]=read().toString();else{assert.equal(tag&7n,2n);const n=Number(read());assert.ok(pos+n<=wire.length);if(key==='4'){(result.cards??=[]).push(decode(framed(wire.subarray(pos,pos+n))));}else result[key]=wire.subarray(pos,pos+n).toString();pos+=n;}}return result;
}
const upstream=http.createServer((req,res)=>{assert.ok(req.url?.startsWith('http://fixture.invalid/'));req.resume();res.writeHead(200,{'content-type':'application/grpc','trailer':'grpc-status'});res.write(upstreamBody);res.addTrailers({'grpc-status':'0'});res.end();});
upstream.on('connect',(_req,socket)=>socket.end('HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n'));
await new Promise(r=>upstream.listen(0,'127.0.0.1',r));
const upstreamURL=`http://127.0.0.1:${upstream.address().port}`;
const worker=new NetworkWorker(store,runId,{upstreamEnv:async()=>({HTTP_PROXY:upstreamURL,HTTPS_PROXY:upstreamURL,http_proxy:upstreamURL,https_proxy:upstreamURL,NO_PROXY:'localhost,127.0.0.1',no_proxy:'localhost,127.0.0.1'})});
const lab=new Lab(store,async(method,input)=>{assert.equal(method,'debug.apply');await worker.activate(await store.get('scenarios',input.scenarioId),schemaPath);},async()=>({scenarioId:(await worker.flows()).scenarioId,observedAt:new Date().toISOString()}));
let info;
async function send(secure=true,aid=42){const body=framed(Buffer.concat([varint(8),varint(aid)]));
 if(serial){const result=JSON.parse(await adbCall(['shell',remote+'/client','-proxy',`http://127.0.0.1:${reversePort}`,'-ca',remote+'/ca.pem','-url',`${secure?'https':'http'}://${host}${method}`,'-aid',String(aid)]));result.body=Buffer.from(result.body,'base64');result.trailers=Object.fromEntries(Object.entries(result.trailers).map(([k,v])=>[k.toLowerCase(),v]));if(secure)assert.equal(result.proto,'HTTP/2.0');return result;}
 if(!secure)return new Promise((resolve,reject)=>{const req=http.request(`http://${info.proxy}`,{method:'POST',path:`http://${host}${method}`,headers:{host,'content-type':'application/grpc',connection:'close'}},res=>{const chunks=[];res.on('data',b=>chunks.push(b));res.on('end',()=>resolve({body:Buffer.concat(chunks),trailers:res.trailers,status:res.statusCode}));res.on('error',reject);});req.setTimeout(10000,()=>req.destroy(Error('HTTP deadline')));req.on('error',reject);req.end(body);});
 const ca=await readFile(info.ca);
 return new Promise((resolve,reject)=>{let client,socket,tunnel;const chunks=[];let trailers={},status;
  const timer=setTimeout(()=>finish(Error('TLS/H2 deadline')),10000);
  const finish=(error,result)=>{clearTimeout(timer);client?.destroy();socket?.destroy();tunnel?.destroy();error?reject(error):resolve(result);};
  tunnel=http.request(`http://${info.proxy}`,{method:'CONNECT',path:host+':443'});tunnel.on('error',e=>finish(e));
  tunnel.on('connect',(response,raw,head)=>{if(response.statusCode!==200||head.length)return finish(Error('CONNECT failed'));socket=tls.connect({socket:raw,ca,servername:host,ALPNProtocols:['h2'],rejectUnauthorized:true});socket.on('error',e=>finish(e));
   socket.once('secureConnect',()=>{if(socket.alpnProtocol!=='h2')return finish(Error('ALPN is not h2'));client=http2.connect(`https://${host}`,{createConnection:()=>socket});client.on('error',e=>finish(e));const req=client.request({':method':'POST',':path':method,'content-type':'application/grpc','te':'trailers'});req.on('response',h=>{status=h[':status'];});req.on('trailers',h=>{trailers={...h};});req.on('data',b=>chunks.push(b));req.on('error',e=>finish(e));req.on('end',()=>finish(undefined,{body:Buffer.concat(chunks),trailers,status,alpn:'h2',certificateVerified:socket.authorized}));req.end(body);});
  });tunnel.end();
 });
}
try{
 info=await worker.start();
 if(serial){
  originalReverse=await adbCall(['reverse','--list']);
  const abi=await adbCall(['shell','getprop','ro.product.cpu.abi']);assert.ok(['arm64-v8a','x86_64'].includes(abi));
  const binary=path.join(output,'pb-client');
  await exec('go',['build','-o',binary,path.join(repo,'scripts/fixtures/pb-client.go')],{env:{...process.env,CGO_ENABLED:'0',GOOS:'linux',GOARCH:abi==='arm64-v8a'?'arm64':'amd64'},timeout:120000});
  remote=`/data/local/tmp/vela-pb-${Date.now()}-${process.pid}`;
  await adbCall(['shell','mkdir',remote]);await adbCall(['push',binary,remote+'/client']);await adbCall(['push',info.ca,remote+'/ca.pem']);await adbCall(['shell','chmod','700',remote+'/client']);
  reversePort=await adbCall(['reverse','tcp:0','tcp:'+info.proxy.split(':')[1]]);assert.match(reversePort,/^\d+$/);
 }
 const schema=await protocolQuery(store,project,{symbol:method});
 report.schemaHash=schema.schemaHash;assert.notEqual(schema.schemaHash,schema.schemaFileHash);
 const seed=createScenario(project.id,'seed',[RuleSchema.parse({id:'seed',host,path:method,method:'POST',protocol:'grpc',body:{title:'original',count:'9223372036854775807',gateway:'gateway untouched'}})]);
 await worker.activate(seed,schemaPath);await store.put('runs/'+runId,'contract',{debug:true,scenario:seed});
 const captured=await send();assert.equal(captured.status,200);assert.equal(captured.trailers['grpc-status'],'0');assert.equal(captured.certificateVerified,true);assert.equal(decode(captured.body)['2'],'9223372036854775807');
 const flow=(await worker.snapshot()).flows.find(f=>f.complete&&f.schemaHash===schema.schemaHash);assert.ok(flow);
 const document=await lab.handle('lab.from_flow',{runId,flowId:flow.id});
 assert.equal(document.rules[0].schemaHash,schema.schemaHash);check('Captured TLS/H2 PB became a document using canonical descriptor hash, not proto file hash');
 const {id,revision,projectId,hash,updatedAt,...content}=document;
 content.rules[0].body.title='edited on desktop';
 const saved=await lab.handle('lab.save',{id,revision,content});
 await lab.handle('lab.activate',{runId,selections:[{documentId:id,revision:saved.revision}]});
 const changed=await send();assert.equal(changed.trailers['grpc-status'],'0');assert.equal(changed.certificateVerified,true);assert.deepEqual(decode(changed.body),{'1':'edited on desktop','2':'9223372036854775807','3':'gateway untouched'});
 check('Saved PB replacement activated through Lab and production proxy; TLS verified, HTTP/2 trailers and exact int64 survived');
 const before=await lab.activation(runId);
 const wrong=await lab.library.create(project.id,{...content,title:'stale schema',rules:[{...content.rules[0],schemaHash:'stale'}]});
 await assert.rejects(lab.handle('lab.activate',{runId,selections:[{documentId:wrong.id,revision:1}]}),/schema hash/);
 const after=await lab.activation(runId);assert.equal(after.scenarioId,before.scenarioId);assert.equal(after.lastAttempt.status,'failed');assert.equal(decode((await send()).body)['1'],'edited on desktop');
 check('Stale-schema activation rejected; independently read active identity and wire response still matched previous revision');
 const patches=[{op:'test',path:'/title',value:'original'},{op:'replace',path:'/title',value:'first'}];
 const patchContent={title:'live PB patch',rules:[RuleSchema.parse({id:'patch',host,path:method,method:'POST',protocol:'grpc',mode:'pb_patch',schemaHash:schema.schemaHash,requestFields:{'/aid':'42'},body:{title:'first',count:'9223372036854775807',gateway:'gateway untouched'},patches})]};
 const patchDoc=await lab.library.create(project.id,patchContent);
 patchContent.rules[0].body.title='second';
 const patchSaved=await lab.handle('lab.save',{id:patchDoc.id,revision:1,content:patchContent});
 await lab.handle('lab.activate',{runId,selections:[{documentId:patchDoc.id,revision:patchSaved.revision}]});
 const patched=await send(false);assert.equal(patched.trailers['grpc-status'],'0');assert.deepEqual(decode(patched.body),{'1':'second','2':'9223372036854775807','3':'gateway untouched','19000':'73'});
 const unmatched=await send(false,43);assert.deepEqual(unmatched.body,upstreamBody);
 const snapshot=await worker.snapshot();assert.ok(snapshot.flows.some(f=>f.appliedPatches?.length===4&&!f.patchSkipped));
 check('Editing existing PB patch changed actual wire output; unknown field 19000, gateway, int64 and request identity preserved; different aid was byte-identical upstream');
 await lab.handle('lab.activate',{runId,selections:[]});assert.deepEqual((await send(false)).body,upstreamBody);
 check('Disabling restored the unmodified upstream wire');
 const card=(id,title)=>Buffer.concat([varint(8),varint(id),field(2,title),varint(19001*8),varint(id)]);
 // Captured order is 42,11; the actual response now returns 11,42.
 upstreamBody=framed(Buffer.concat([field(1,'original'),varint(16),varint('9223372036854775807'),field(3,'gateway untouched'),field(4,card(11,'other')),field(4,card(42,'original')),varint(19000*8),varint(73)]));
 const selector={collection:'/cards',field:'/id',equals:'42'};
 const cardContent={title:'card identity',rules:[RuleSchema.parse({id:'card',host,path:method,method:'POST',protocol:'grpc',mode:'pb_patch',schemaHash:schema.schemaHash,requestFields:{'/aid':'42'},body:{title:'original',count:'9223372036854775807',gateway:'gateway untouched',cards:[{id:'42',title:'first'},{id:'11',title:'other'}]},patches:[{op:'test',path:'/cards/0/title',value:'original',selector},{op:'replace',path:'/cards/0/title',value:'first',selector}]})]};
 const cardDoc=await lab.library.create(project.id,cardContent);
 cardContent.rules[0].body.cards[0].title='second';
 const cardSaved=await lab.handle('lab.save',{id:cardDoc.id,revision:1,content:cardContent});
 assert.ok(cardSaved.rules[0].patches.every(p=>p.selector?.equals==='42'));
 await lab.handle('lab.activate',{runId,selections:[{documentId:cardDoc.id,revision:2}]});
 const reordered=decode((await send(false)).body);assert.deepEqual(reordered.cards,[{'1':'11','2':'other','19001':'11'},{'1':'42','2':'second','19001':'42'}]);assert.equal(reordered['19000'],'73');
 check('After upstream card reorder, edited patch followed id 42; other card and nested unknown PB fields remained intact');
 await lab.handle('lab.activate',{runId,selections:[]});
 await send(false);const currentFlows=(await worker.snapshot()).flows;const rawFlow=currentFlows.filter(f=>!f.ruleId&&f.complete&&f.responseJson?.cards?.length===2).at(-1);assert.ok(rawFlow);
 const editedResponse=structuredClone(rawFlow.responseJson);editedResponse.cards.find(c=>c.id==='42').title='from capture';
 await assert.rejects(lab.handle('lab.from_flow',{runId,flowId:rawFlow.id,mode:'pb_patch',text:JSON.stringify(editedResponse),requestFields:{'/aid':'99'},listIdentities:[{collection:'/cards',field:'/id'}]}),/请求条件/);
 const capturedCard=await lab.handle('lab.from_flow',{runId,flowId:rawFlow.id,mode:'pb_patch',text:JSON.stringify(editedResponse),requestFields:{'/aid':'42'},listIdentities:[{collection:'/cards',field:'/id'}]});
 assert.ok(capturedCard.rules[0].patches.every(p=>p.selector?.equals==='42'));
 await lab.handle('lab.activate',{runId,selections:[{documentId:capturedCard.id,revision:1}]});
 assert.equal(decode((await send(false)).body).cards[1]['2'],'from capture');
 check('Captured list identity generated guarded field edits; forged request value rejected; actual simulator received the selected-card edit');
 await lab.handle('lab.activate',{runId,selections:[]});

 report.passed=true;
}catch(error){report.passed=false;report.error=String(error.stack??error);}
finally{
 if(serial){
  if(reversePort)try{await adbCall(['reverse','--remove','tcp:'+reversePort]);}catch(e){report.cleanupErrors.push(String(e));}
  if(remote)try{await adbCall(['shell','rm','-r',remote]);}catch(e){report.cleanupErrors.push(String(e));}
  if(originalReverse!==undefined)try{assert.equal(await adbCall(['reverse','--list']),originalReverse);report.reverseRestored=true;}catch(e){report.cleanupErrors.push(String(e));}
 }
 try{await worker.stop();}catch(e){report.cleanupErrors.push(String(e));}
 lab.close();upstream.closeAllConnections();await new Promise(r=>upstream.close(r));
 if(report.cleanupErrors.length)report.passed=false;
 await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2)+'\n',{mode:0o600});
 console.log(JSON.stringify({...report,report:path.join(output,'report.json')}));if(!report.passed)process.exitCode=1;
}
