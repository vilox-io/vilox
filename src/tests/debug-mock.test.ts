import test from 'node:test';import assert from 'node:assert/strict';
import {capturedMock,changedFields} from '../debug-mock.js';
import {stringifyExactJSON} from '../exact-json.js';
import type {NetworkFlow} from '../contracts.js';
const flow:NetworkFlow={id:'f',scenarioId:'initial',method:'GET',url:'https://app.example/feed?slot=home&ts=12',status:200,startedAt:new Date().toISOString(),complete:true,responseJson:{title:'原始',other:{enabled:true}},contentType:'application/json'};
test('manual variants preserve the captured response and explicit match scope',()=>{
 const scene=capturedMock('p','run',flow,'empty title','{"title":"","other":{"enabled":true}}',['slot']);
 assert.deepEqual(scene.rules[0]!.queryFields,{slot:'home'});assert.equal(scene.rules[0]!.mode,'replace');assert.equal((flow.responseJson as any).title,'原始');assert.deepEqual(JSON.parse(scene.notes).changedFields,['/title']);assert.deepEqual(scene.caseIds,[]);
 const sibling=capturedMock('p','run',flow,'long title','{"title":"long"}',[]);assert.notEqual(scene.id,sibling.id);assert.notEqual(scene.rules[0]!.id,sibling.rules[0]!.id);
});
test('unsafe source formats and ambiguous query matches cannot become usable Mock rules',()=>{
 for(const patch of [{complete:false},{truncated:true},{decodeError:'broken'},{contentType:'application/grpc'},{url:'https://app.example:8080/feed'},{url:'https://app.example/feed?slot=1&slot=2'}])assert.throws(()=>capturedMock('p','run',{...flow,...patch},'x','{}',['slot']));
 assert.throws(()=>capturedMock('p','run',flow,'x','not json',[]));
});
test('int64 editing and field differences remain exact',()=>{
 const scene=capturedMock('p','run',flow,'large','{"id":9223372036854775807}',[]);assert.equal(stringifyExactJSON(scene.rules[0]!.body),'{"id":9223372036854775807}');
 assert.deepEqual(changedFields({a:{'x/y':1}},{a:{'x/y':2}}),['/a/x~1y']);
});

test('PB editing retains typed patches and rejects unbound request identities',()=>{
 const f={...flow,method:'POST',url:'https://grpc.biliapi.net/test.Service/Get',grpcStatus:'0',contentType:'application/grpc',schemaHash:'h',requestComplete:true,requestJson:{aid:'42'},responseJson:{card:{title:'old'},unknown:{value:9}}};
 assert.throws(()=>capturedMock('p','r',f,'pb','{"card":{"title":"new"},"unknown":{"value":9}}',[],{schemaHash:'h'}),/身份/);
 const scene=capturedMock('p','r',f,'pb','{"card":{"title":"new"},"unknown":{"value":9}}',[],{schemaHash:'h',requestFields:{'/aid':'42'}});
 assert.equal(scene.rules[0]!.mode,'pb_patch');assert.deepEqual(scene.rules[0]!.patches.map(p=>[p.op,p.path]),[['test','/card/title'],['replace','/card/title']]);
 assert.throws(()=>capturedMock('p','r',f,'pb','{}',[],{schemaHash:'wrong',requestFields:{'/aid':'42'}}),/描述符/);
});

test('captured PB card changes require explicit unique identity and keep leaf patches bound to it',()=>{
 const f={...flow,method:'POST',url:'https://grpc.biliapi.net/test.Service/Get',grpcStatus:'0',contentType:'application/grpc',schemaHash:'h',requestComplete:true,requestJson:{aid:'42'},responseJson:{cards:[{id:'42',title:'old'},{id:'11',title:'other'}],gateway:'keep'}};
 const text=JSON.stringify({...f.responseJson,cards:[{id:'42',title:'new'},{id:'11',title:'other'}]});
 const options={schemaHash:'h',requestFields:{'/aid':'42'},listIdentities:[{collection:'/cards',field:'/id'}]};
 const rule=capturedMock('p','r',f,'pb',text,[],options).rules[0]!;
 assert.deepEqual(rule.patches,[{op:'test',path:'/cards/0/title',value:'old',selector:{collection:'/cards',field:'/id',equals:'42'}},{op:'replace',path:'/cards/0/title',value:'new',selector:{collection:'/cards',field:'/id',equals:'42'}}]);
 assert.throws(()=>capturedMock('p','r',f,'pb',text,[],{...options,listIdentities:[]}),/卡片身份/);
 assert.throws(()=>capturedMock('p','r',{...f,responseJson:{...f.responseJson,cards:[{id:'42',title:'old'},{id:'42',title:'other'}]}},'pb',text,[],options),/身份重复/);
 assert.throws(()=>capturedMock('p','r',f,'pb',text,[],{...options,listIdentities:[...options.listIdentities,...options.listIdentities]}),/只能选择一个/);
 assert.throws(()=>capturedMock('p','r',f,'pb',JSON.stringify({gateway:'keep'}),[],options),/不能移除动态卡片的身份范围/);
});
