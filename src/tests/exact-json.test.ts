import test from 'node:test';import assert from 'node:assert/strict';import {mkdtemp,mkdir,writeFile} from 'node:fs/promises';import os from 'node:os';import path from 'node:path';
import {parseExactJSON,stringifyExactJSON,exactNumberKey} from '../exact-json.js';import {parseMockJson} from '../mock-intake.js';import {Store} from '../store.js';import {readTraffic} from '../traffic.js';import {linkViewAdExposure} from '../ad-exposure.js';
test('mock integer token survives import, immutable storage and raw rendering without changing normal floats',async()=>{
 const input='{"creative_id":9223372036854775807,"ratio":0.75,"negative":-9223372036854775808}';
 const parsed=parseMockJson(input);assert.equal(parsed.kind,'body');if(parsed.kind!=='body')return;
 assert.deepEqual(parsed.body.creative_id,{[exactNumberKey]:'9223372036854775807'});assert.equal(parsed.body.ratio,.75);
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-exact-')));await store.put('scenes','one',parsed,true);
 const saved=await store.get<any>('scenes','one');assert.equal(stringifyExactJSON(saved.body),input);
 assert.throws(()=>parseMockJson('{"__vela_exact_json_number__":"123"}'),/有效 JSON/);
 for(const marker of [{[exactNumberKey]:'1',extra:true},{[exactNumberKey]:'1e'},{[exactNumberKey]:1}])assert.throws(()=>parseExactJSON(JSON.stringify(marker)),/Invalid/);
});
test('archived numeric identities remain exact and match protobuf string identities in exposure evidence',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-flow-exact-')));await store.put('runs','run',{id:'run'});await mkdir(store.file('runs','run','network'),{recursive:true});
 const base={complete:true,requestComplete:true,status:200,startedAt:'2026-01-01T00:00:00Z'};
 const view={...base,id:'view',method:'POST',url:'https://grpc.biliapi.net/bilibili.app.viewunite.v1.View/View',grpcStatus:'0',requestJson:{aid:'7'},responseJson:{cm:{sourceContentItem:[{sourceContent:{adContent:{creativeId:'9223372036854775807'},requestId:'r',sourceId:'s',resourceId:'9'}}]}}};
 const wise={...base,id:'wise',method:'POST',url:'https://cm.bilibili.com/cm/api/fees/wise',requestJson:{uploads:[{creative_id:{[exactNumberKey]:'9223372036854775807'},request_id:'r',src_id:'s',resource_id:'9',av_id:'7',event:'show'}]}};
 await writeFile(store.file('runs','run','network','flow_a.json'),JSON.stringify(view));await writeFile(store.file('runs','run','network','flow_b.json'),stringifyExactJSON(wise));
 const links=linkViewAdExposure(await readTraffic(store,'run'));assert.equal(links[0]!.creativeId,'9223372036854775807');assert.equal(links[0]!.events[0]!.event,'show');
});


test('historical exact numbers remain readable without changing frozen marker bytes',()=>{
 const text='{"__mtest_exact_json_number__":"9223372036854775807"}';
 const value=parseExactJSON(text);assert.equal(JSON.stringify(value),text);
 assert.equal(stringifyExactJSON(value),'9223372036854775807');
 assert.throws(()=>parseExactJSON(text,false),/reserved/);
 assert.throws(()=>parseExactJSON('{"__mtest_exact_json_number__":"x"}'),/Invalid/);
});
