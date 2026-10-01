import test from 'node:test';
import assert from 'node:assert/strict';
import {iosAbsent} from '../../packages/device/dist/ios-query.js';
import {wdaElements} from '../../packages/device/dist/ios-wda.js';
import {evaluateCondition} from '../../packages/device/dist/condition.js';

test('XCTest native absence proof supports scoped queries without pretending source is complete',async()=>{
 const calls:string[]=[];
 const absent=await iosAbsent(async(method,route)=>{
  calls.push(route);
  if(route==='/elements')return[{ELEMENT:'container'}];
  if(route.includes('/mtest/'))return{type:'Other',identifier:'card',label:'Card',value:null};
  if(route==='/element/container/elements')return[];
  throw Error('Unexpected query');
 },{text:'Loading',within:{resourceId:'card'}});
 assert.equal(absent,true);assert.ok(calls.includes('/element/container/elements'));
 const observation={elements:[],width:400,height:800,treeComplete:false,absenceProof:{source:'xctest-native-query' as const,selector:{resourceId:'missing'}}};
 assert.equal(evaluateCondition(observation,{selector:{resourceId:'missing'},state:'absent'}).status,'matched');
 assert.equal(evaluateCondition(observation,{selector:{resourceId:'other'},state:'absent'}).status,'inconclusive');
});

test('raw XCTest values are compared exactly, including numeric values and placeholders',async()=>{
 const make=(raw:unknown)=>async(method:string,route:string)=>route==='/elements'?[{ELEMENT:'input'}]:raw;
 assert.equal(await iosAbsent(make({type:'TextField',identifier:'',label:'placeholder',value:0}),{text:'0'}),false);
 assert.equal(await iosAbsent(make({type:'TextField',identifier:'',label:'placeholder',value:''}),{text:'placeholder'}),true);
 assert.equal(await iosAbsent(make({value:''}),{text:'placeholder'}),false,'older runner cannot prove absence');
});
test('native absence role lookup agrees with normalized iOS text and textbox roles',async()=>{
 const native=[
  {type:'XCUIElementTypeTextView',identifier:'notes',label:'Notes',value:'line one'},
  {type:'SearchField',identifier:'search',label:'Find',value:'query'},
  {type:'StaticText',identifier:'caption',label:'Caption',value:'Caption'}
 ];
 const call=async(_method:string,route:string)=>route==='/elements'?native.map((_,index)=>({ELEMENT:String(index)})):native[Number(route.match(/element\/(\d+)/)?.[1])];
 assert.equal(await iosAbsent(call,{role:'textbox'}),false);
 assert.equal(await iosAbsent(call,{role:'text'}),false);
 assert.equal(await iosAbsent(call,{role:'checkbox'}),true);
});
test('native XCTest CheckBox role agrees between WDA normalization and absence queries',async()=>{
 const native={type:'XCUIElementTypeCheckBox',identifier:'agree',label:'Agree',value:'0',rect:{x:0,y:0,width:100,height:30}};
 const normalized=wdaElements({children:[native]});assert.equal(normalized.length,1);assert.equal(normalized[0]!.className,'CheckBox');assert.equal(normalized[0]!.role,'checkbox');
 const present=await iosAbsent(async(_method,route)=>route==='/elements'?[{ELEMENT:'checkbox'}]:native,{role:'checkbox'});
 assert.equal(present,false,'native absence must not claim a normalized checkbox is missing');
});

test('secure native absence uses type only, remains redacted and never guesses missing identity',async()=>{
 const routes:string[]=[];
 const call=async(_method:string,route:string)=>{routes.push(route);if(route==='/elements')return[{ELEMENT:'secure-uuid'}];if(route==='/mtest/element/secure-uuid/value')throw Error('Password value is not exposed');if(route==='/element/secure-uuid/name')return'XCUIElementTypeSecureTextField';throw Error('Unexpected query');};
 assert.equal(await iosAbsent(call,{role:'textbox'}),false,'secure field is present under its semantic role');
 assert.equal(await iosAbsent(call,{role:'text'}),true,'secure field does not acquire the label role');
 assert.equal(await iosAbsent(call,{className:'SecureTextField'}),false);
 assert.equal(await iosAbsent(call,{resourceId:'unknown-secure-id'}),false,'secure identity is unavailable and cannot prove absence');
 assert.ok(routes.includes('/element/secure-uuid/name'));
});

test('native query refuses incomplete candidates, missing containers and ambiguous containers',async()=>{
 assert.equal(await iosAbsent(async()=>Array.from({length:129},()=>({ELEMENT:'x'})),{text:'missing'}),false);
 assert.equal(await iosAbsent(async()=>[],{text:'missing',within:{resourceId:'card'}}),false);
 const query=async(method:string,route:string)=>route==='/elements'?[{ELEMENT:'a'},{ELEMENT:'b'}]:{type:'Other',identifier:'card',label:'',value:null};
 assert.equal(await iosAbsent(query,{text:'missing',within:{resourceId:'card'}}),false);
});
