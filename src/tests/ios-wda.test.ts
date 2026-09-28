import test from 'node:test';import assert from 'node:assert/strict';
import {IosDriver,wdaElements,physicalIosDevices,type WdaTransport} from '../../packages/device/dist/ios-wda.js';import {runtimeCapabilities} from '../../packages/device/dist/runtime-capabilities.js';import {runtimeProtocolVersion} from '@vela/device/protocol';
const device={id:'fixture-iphone',name:'fixture',platform:'ios' as const,kind:'physical' as const,status:'device'};
function fixture(){let value='old',x=10;const calls:{method:string;route:string;body:any}[]=[];let closed=false;
const field=()=>({type:'TextView',rawIdentifier:null,label:'search placeholder',value,rect:{x,y:100,width:100,height:40},isEnabled:'1',isVisible:'1'});
const tree=()=>({type:'Application',rect:{x:0,y:0,width:390,height:844},isEnabled:'1',isVisible:'1',children:[field()]});
const transport:WdaTransport={async call(method,route,body:any){calls.push({method,route,body});if(route==='/session')return{sessionId:'session-1',value:{}};if(route.endsWith('/wda/activeAppInfo'))return{value:{bundleId:'app.test'}};if(route.endsWith('/window/size'))return{value:{width:390,height:844}};if(route.includes('/source?'))return{value:tree()};if(route.endsWith('/elements'))return{value:[{ELEMENT:'native-1'}]};if(route.endsWith('/rect'))return{value:{x,y:100,width:100,height:40}};if(route.endsWith('/clear'))value='';if(route.includes('/mtest/element/')&&route.endsWith('/value'))return{value:{value}};if(route.endsWith('/value')){if(method==='POST')value=body.text;else return{value};}return{value:null};},async close(){closed=true;}};
return{driver:new IosDriver(device,async()=>transport),calls,setX:(n:number)=>{x=n},getValue:()=>value,isClosed:()=>closed};}

test('WDA fill works without app identifier through native lookup, clear, type and exact readback',async()=>{const f=fixture();await f.driver.launch('app.test');const obs=await f.driver.observe({screenshot:false}),target=obs.elements.find(e=>e.className==='TextView')!;assert.equal(target.resourceId,'');await f.driver.act({type:'fill',observationId:obs.id,elementId:target.id,text:'中文验证'},obs);assert.equal(f.getValue(),'中文验证');const mutations=f.calls.filter(c=>c.method==='POST'&&(c.route.endsWith('/clear')||c.route.endsWith('/value')));assert.equal(mutations.length,2);assert.match(f.calls.find(c=>c.route.endsWith('/elements'))!.body.value,/type == "XCUIElementTypeTextView"/);await f.driver.close();assert.equal(f.isClosed(),true);});
test('WDA target moves before action: no click or write is sent',async()=>{const f=fixture();await f.driver.launch('app.test');const o=await f.driver.observe({screenshot:false});f.setX(80);await assert.rejects(f.driver.act({type:'fill',observationId:o.id,elementId:o.elements[1]!.id,text:'new'},o),/moved or is ambiguous/);assert.equal(f.calls.some(c=>c.route.endsWith('/clear')),false);await f.driver.close();});
test('WDA source preserves disabled, hidden and sensitive field semantics',()=>{const elements=wdaElements({type:'SecureTextField',rawIdentifier:null,label:'secret',value:'secret',isVisible:'0',isEnabled:'0',rect:{x:0,y:0,width:20,height:20}});assert.equal(elements[0]!.visible,false);assert.equal(elements[0]!.enabled,false);assert.equal(elements[0]!.description,'');assert.equal(elements[0]!.text,'');});
test('iOS discovery excludes simulator duplication and reports missing driver explicitly',()=>{const make=(reality:string)=>({hardwareProperties:{reality,platform:'iOS',udid:'id'},deviceProperties:{name:'iPhone'},connectionProperties:{tunnelState:'connected',pairingState:'paired'}});assert.equal(physicalIosDevices({result:{devices:[make('physical'),make('simulated')]}},false)[0]!.status,'driver_unavailable');assert.equal(physicalIosDevices({result:{devices:[make('physical'),make('simulated')]}},true).length,1);});
test('capabilities match protocol and do not invent an iOS back button',()=>{const c=runtimeCapabilities();assert.equal(c.protocolVersion,runtimeProtocolVersion);const commands:string[]=c.platforms.find(p=>p.platform==='ios')!.commands;assert.equal(commands.includes('back'),false);});

test('iOS per-node visibility does not hide a visible child under a nonvisible AX container',async()=>{
 const {targetRect}=await import('../../packages/device/dist/viewport.js');const root:any={id:'root',visible:false,className:'Other',bounds:[0,0,390,844],clickable:false};const child:any={id:'field',parentId:'root',visible:true,enabled:true,className:'TextField',bounds:[32,278,370,313],clickable:true};const o:any={visibilityModel:'per-node',width:390,height:844,elements:[root,child]};assert.deepEqual(targetRect(child,o),child.bounds);assert.equal(targetRect(child,{...o,visibilityModel:'ancestor-clipped'}),undefined);
});

test('iOS URL navigation is bound to the observed App, rather than a system-wide open',async()=>{const f=fixture();await f.driver.launch('app.test');const o=await f.driver.observe({screenshot:false});await f.driver.act({type:'open_url',url:'bilibili://search',observationId:o.id},o);const request=f.calls.find(c=>c.route.endsWith('/url'));assert.deepEqual(request?.body,{url:'bilibili://search',bundleId:'app.test'});await f.driver.close();});

test('iOS swipe duration controls pointer movement, not a long press; viewport endpoints stay in bounds',async()=>{
 const f=fixture();await f.driver.launch('app.test');const o=await f.driver.observe({screenshot:false});
 await f.driver.act({type:'swipe',observationId:o.id,fromX:1,fromY:1,toX:0,toY:0,durationMs:300},o);
 const mutations=f.calls.filter(c=>c.route.endsWith('/actions'));assert.equal(mutations.length,1);
 assert.deepEqual(mutations[0]!.body.actions[0].actions,[
  {type:'pointerMove',duration:0,origin:'viewport',x:389,y:843},
  {type:'pointerDown',button:0},
  {type:'pointerMove',duration:300,origin:'viewport',x:0,y:0},
  {type:'pointerUp',button:0},
 ]);assert.equal(f.calls.some(c=>c.route.includes('dragfromtoforduration')),false);await f.driver.close();
});
test('iOS display changes reject coordinate gestures before dispatch',async()=>{
 const f=fixture();await f.driver.launch('app.test');const o=await f.driver.observe({screenshot:false});
 await assert.rejects(f.driver.act({type:'swipe',observationId:o.id,fromX:.5,fromY:.8,toX:.5,toY:.2,durationMs:300},{...o,width:844,height:390}),/display geometry changed/);
 assert.equal(f.calls.some(c=>c.route.endsWith('/actions')),false);await f.driver.close();
});
