import assert from 'node:assert/strict';
import test from 'node:test';
import {encodePng} from '@vilox/device/integration';
import {VisionAdapterSchema,type ModelObservation} from '@vilox/wright';
import {prepareVisionImage,decodeVisionTarget,visionResponseFormat,visionLocateInstructions} from '../vision-adapter.js';

function frame():ModelObservation{
 return{id:'native-protocol',appId:'dev.vilox.demo',at:'2026-10-07T00:00:00Z',width:128,height:50,elements:[],omittedElements:0,truncatedFields:0,treeComplete:true,screenshot:encodePng(256,100,Buffer.alloc(256*100*4,255)).toString('base64')};
}
const native=(family:'qwen3'|'doubao-seed')=>VisionAdapterSchema.parse({family,coordinates:'normalized-1000',output:'native-json',image:{maxEdge:128,padToMultiple:32}});

await test('visual families declare their coordinate and generation contracts without guessing a model name',()=>{
 for(const family of ['qwen3','doubao-seed'] as const){
  const adapter=native(family);assert.equal(adapter.order,'xy');
  assert.throws(()=>VisionAdapterSchema.parse({...adapter,coordinates:'pixels'}),/normalized-1000/);
  assert.throws(()=>VisionAdapterSchema.parse({...adapter,order:'yx'}),/normalized-1000/);
 }
 assert.throws(()=>VisionAdapterSchema.parse({...native('qwen3'),family:'generic'}),/explicitly declared/);
 const qwen=VisionAdapterSchema.parse({...native('qwen3'),request:{qwen:{parameterLocation:'chat-template',thinking:{enabled:true},reasoningEffort:'xhigh',preserveThinking:false}}});
 assert.equal(qwen.request?.qwen?.preserveThinking,false);
 assert.throws(()=>VisionAdapterSchema.parse({...native('qwen3'),request:{qwen:{reasoningEffort:'xhigh'}}}),/parameter location explicitly/);
 assert.throws(()=>VisionAdapterSchema.parse({...qwen,request:{qwen:{parameterLocation:'top-level',reasoningEffort:'xhigh',thinking:{enabled:true,budgetTokens:2048}}}}),/not both/);
 assert.throws(()=>VisionAdapterSchema.parse({...native('qwen3'),request:{qwen:{highResolution:true}}}),/high-resolution/);
 assert.throws(()=>VisionAdapterSchema.parse({...native('doubao-seed'),request:{qwen:{thinking:{enabled:true}}}}),/declared Qwen/);
 assert.throws(()=>VisionAdapterSchema.parse({...native('doubao-seed'),request:{doubao:{thinking:{enabled:false},reasoningEffort:'high'}}}),/explicitly enabled/);
 assert.equal(VisionAdapterSchema.parse({...native('doubao-seed'),request:{doubao:{thinking:{enabled:true},reasoningEffort:'high'}}}).request?.doubao?.reasoningEffort,'high');
});

await test('Qwen locating does not force JSON mode; native location prompts preserve ambiguity and stage contracts',()=>{
 const adapter=native('qwen3'),prepared=prepareVisionImage(frame(),adapter);
 assert.deepEqual(visionResponseFormat(adapter),{type:'text'});
 assert.deepEqual(visionResponseFormat({...adapter,request:{jsonMode:true}}),{type:'json_object'});
 assert.deepEqual(visionResponseFormat(native('doubao-seed')),{type:'json_object'});
 const prompt=visionLocateInstructions(prepared,'precise');assert.match(prompt,/bbox_2d/);assert.match(prompt,/point/);assert.match(prompt,/ambiguous/);assert.match(prompt,/Never infer test success/);
 assert.match(visionLocateInstructions(prepared,'search'),/never a point/);
});

await test('native bbox and point fixtures map resizing, high DPR and padded image coordinates back to native content',()=>{
 // A 256x100 screenshot represents a 128x50 device. It is sent as 128x64,
 // including 14 rows of padding; normalized coordinates refer to that canvas.
 for(const family of ['qwen3','doubao-seed'] as const){
  const prepared=prepareVisionImage(frame(),native(family));assert.equal(prepared.geometry.height,50);assert.equal(prepared.geometry.canvasHeight,64);
  const box=decodeVisionTarget('{"bbox_2d":[250,125,500,375],"label":"Submit"}',prepared);
  assert.equal(box.status,'found');if(box.status==='found')assert.deepEqual(box.bounds,{x:.25,y:.16,width:.25,height:.32});
  const point=decodeVisionTarget('{"point":[500,500]}',prepared);assert.equal(point.status,'found');
  if(point.status==='found'){assert.equal(point.bounds.width*128,1);assert.equal(point.bounds.height*50,1);assert.equal((point.bounds.x+point.bounds.width/2)*128,64);assert.equal((point.bounds.y+point.bounds.height/2)*50,32);}
  assert.throws(()=>decodeVisionTarget('{"bbox_2d":[250,500,500,1000]}',prepared),/outside image content/);
  assert.throws(()=>decodeVisionTarget('{"point":[1000,500]}',prepared),/outside image content/);
  assert.throws(()=>decodeVisionTarget('{"bbox_2d":[250,125,251,126]}',prepared),/smaller than one native/);
  const edge=decodeVisionTarget('{"point":[0,0]}',prepared);assert.equal(edge.status,'found');if(edge.status==='found'){assert.equal(edge.bounds.x,0);assert.equal(edge.bounds.y,0);assert.equal(edge.bounds.width*128,1);}
 }
});

await test('native refusal and multiple candidates cannot silently turn into a chosen target',()=>{
 const prepared=prepareVisionImage(frame(),native('qwen3'));
 assert.equal(decodeVisionTarget('{"status":"ambiguous","reason":"Two matching buttons"}',prepared).status,'ambiguous');
 assert.equal(decodeVisionTarget('[{"bbox_2d":[250,125,500,375]},{"point":[700,300]}]',prepared).status,'ambiguous');
 assert.equal(decodeVisionTarget('[]',prepared).status,'not_found');
 assert.equal(decodeVisionTarget('```json\n[{"bbox_2d":[250,125,500,375]}]\n```',prepared).status,'found');
 for(const malformed of ['{"bbox_2d":[500,125,250,375]}','{"bbox_2d":[250,125,500]}','{"bbox_2d":[250,125,500,375],"point":[400,200]}','{"bbox_2d":[250,125,500,375],"execute":"tap"}','{"point":["500",500]}','{"point":[1e309,500]}','{"point":[500,500]} trailing','click(500,500)','[{"point":[500,500]}, {"error":"bad output"}]','[{"point":[500,500]},{"bbox_2d":[-1,0,10,20]}]'])assert.throws(()=>decodeVisionTarget(malformed,prepared));
});

await test('search results must be actual bounded areas before the precision call',()=>{
 const prepared=prepareVisionImage(frame(),native('doubao-seed'));
 assert.equal(decodeVisionTarget('{"bbox_2d":[250,125,500,375]}',prepared,'search').status,'found');
 assert.throws(()=>decodeVisionTarget('{"point":[500,500]}',prepared,'search'),/not a point/);
 assert.throws(()=>decodeVisionTarget('{"bbox_2d":[0,0,1000,781.25]}',prepared,'search'),/must reduce/);
 assert.throws(()=>decodeVisionTarget('{"bbox_2d":[100,100,140,500]}',prepared,'search'),/at least 5%/);
});
