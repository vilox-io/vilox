import test from 'node:test';import assert from 'node:assert/strict';
import {IosDriver,wdaElements,physicalIosDevices,type WdaTransport} from '../../packages/device/dist/ios-wda.js';import {selectElements} from '@vela/device/selectors';import {runtimeCapabilities} from '../../packages/device/dist/runtime-capabilities.js';import {runtimeProtocolVersion} from '@vela/device/protocol';
const device={id:'fixture-iphone',name:'fixture',platform:'ios' as const,kind:'physical' as const,status:'device'};
test('installed build and environment probes are Simulator-only and select the primary display',async()=>{
 const {iosSimulatorDisplay}=await import('../ios-simulator.js');
 assert.equal(new IosDriver(device).appIdentity,undefined);assert.equal(new IosDriver(device).runtimeContext,undefined);
 assert.equal(typeof new IosDriver({...device,kind:'simulator'}).appIdentity,'function');
 const primary='\nPort:\n Class: Display\n Display class: 0\n Default width: 1206\n Default height: 2622\n';
 const external='\nPort:\n Class: Display\n Display class: 1\n Default width: 720\n Default height: 480\n';
 assert.equal(iosSimulatorDisplay(external+primary),'1206x2622');assert.equal(iosSimulatorDisplay(external),null);assert.equal(iosSimulatorDisplay(primary+primary),null);
});
test('iOS session disables quiescence waiting while retaining explicit observation checks',async()=>{
 const f=fixture();await f.driver.launch('app.test');
 const session=f.calls.find(call=>call.route==='/session');
 assert.equal(session?.body.capabilities.alwaysMatch.shouldWaitForQuiescence,false);
 assert.equal(session?.body.capabilities.alwaysMatch.waitForIdleTimeout,2);
 await f.driver.observe({screenshot:false});await f.driver.close();
});
function fixture(){let value='old',x=10;const calls:{method:string;route:string;body:any}[]=[];let closed=false;
const field=()=>({type:'TextView',rawIdentifier:null,label:'search placeholder',value,rect:{x,y:100,width:100,height:40},isEnabled:'1',isVisible:'1'});
const tree=()=>({type:'Application',rect:{x:0,y:0,width:390,height:844},isEnabled:'1',isVisible:'1',children:[field()]});
const transport:WdaTransport={async call(method,route,body:any){calls.push({method,route,body});if(route==='/session')return{sessionId:'session-1',value:{}};if(route.endsWith('/wda/activeAppInfo'))return{value:{bundleId:'app.test'}};if(route.endsWith('/window/size'))return{value:{width:390,height:844}};if(route.includes('/source?'))return{value:tree()};if(route.endsWith('/elements'))return{value:[{ELEMENT:'native-1'}]};if(route.endsWith('/rect'))return{value:{x,y:100,width:100,height:40}};if(route.endsWith('/clear'))value='';if(route.includes('/mtest/element/')&&route.endsWith('/value'))return{value:{value}};if(route.endsWith('/value')){if(method==='POST')value=body.text;else return{value};}return{value:null};},async close(){closed=true;}};
return{driver:new IosDriver(device,async()=>transport),calls,setX:(n:number)=>{x=n},getValue:()=>value,isClosed:()=>closed};}

test('WDA fill works without app identifier through native lookup, clear, type and exact readback',async()=>{const f=fixture();await f.driver.launch('app.test');const obs=await f.driver.observe({screenshot:false}),target=obs.elements.find(e=>e.className==='TextView')!;assert.equal(target.resourceId,'');await f.driver.act({type:'fill',observationId:obs.id,elementId:target.id,text:'中文验证'},obs);assert.equal(f.getValue(),'中文验证');const mutations=f.calls.filter(c=>c.method==='POST'&&(c.route.endsWith('/clear')||c.route.endsWith('/value')));assert.equal(mutations.length,2);assert.match(f.calls.find(c=>c.route.endsWith('/elements'))!.body.value,/type == "XCUIElementTypeTextView"/);await f.driver.close();assert.equal(f.isClosed(),true);});
test('WDA target moves before action: no click or write is sent',async()=>{const f=fixture();await f.driver.launch('app.test');const o=await f.driver.observe({screenshot:false});f.setX(80);await assert.rejects(f.driver.act({type:'fill',observationId:o.id,elementId:o.elements[1]!.id,text:'new'},o),/moved or is ambiguous/);assert.equal(f.calls.some(c=>c.route.endsWith('/clear')),false);await f.driver.close();});
test('WDA native roles include multiline/search/secure inputs, labels and CheckBox without inventing editability',()=>{
 const marker='fixture-only-sensitive-marker';
 const elements=wdaElements({type:'Application',rect:{x:0,y:0,width:390,height:844},children:[
  {type:'XCUIElementTypeTextView',rawIdentifier:'multiline',label:'Notes',value:'read-only',isVisible:'1',isEnabled:'1',rect:{x:0,y:0,width:100,height:40}},
  {type:'XCUIElementTypeSearchField',rawIdentifier:'search',label:'Find',value:'query',isVisible:'1',isEnabled:'1',rect:{x:0,y:50,width:100,height:40}},
  {type:'XCUIElementTypeSecureTextField',rawIdentifier:'secure',label:marker,value:marker,rawValue:marker,placeholderValue:marker,isVisible:'0',isEnabled:'0',rect:{x:0,y:100,width:100,height:40}},
  {type:'XCUIElementTypeStaticText',rawIdentifier:'label',label:'Caption',value:'Caption',isVisible:'1',isEnabled:'1',rect:{x:0,y:150,width:100,height:40}},
  {type:'XCUIElementTypeCheckBox',rawIdentifier:'agree',label:'Agree',value:'0',isVisible:'1',isEnabled:'1',rect:{x:0,y:200,width:100,height:40}}
 ]});
 const textboxes=selectElements(elements,{role:'textbox'}),labels=selectElements(elements,{role:'text'}),checkboxes=selectElements(elements,{role:'checkbox'});
 assert.deepEqual(textboxes.map(element=>element.className),['TextView','SearchField','SecureTextField']);
 assert.equal(textboxes[0]!.editable,undefined);assert.equal(textboxes[1]!.editable,undefined);
 assert.equal(textboxes[2]!.password,true);assert.equal(textboxes[2]!.editable,undefined);assert.equal(textboxes[2]!.enabled,false);
 assert.equal(textboxes[2]!.description,'');assert.equal(textboxes[2]!.text,'');assert.equal(textboxes[2]!.placeholder,'');assert.equal(labels[0]!.className,'StaticText');
 assert.equal(checkboxes.length,1);assert.equal(checkboxes[0]!.className,'CheckBox');
 assert.equal(JSON.stringify(elements).includes(marker),false);
});
test('WDA observation redacts secure source values before publishing the tree',async()=>{
 const marker='fixture-only-sensitive-marker',tree={type:'Application',rect:{x:0,y:0,width:390,height:844},children:[{type:'SecureTextField',label:marker,value:marker,rawValue:marker,placeholderValue:marker,rect:{x:0,y:0,width:100,height:40},isEnabled:'1',isVisible:'1'}]};
 const transport:WdaTransport={async call(_method,route){if(route==='/wda/locked')return{value:false};if(route==='/session')return{sessionId:'session',value:{}};if(route.includes('/activeAppInfo'))return{value:{bundleId:'app.test'}};if(route.includes('/source?'))return{value:tree};return{value:null};},async close(){}};
 const driver=new IosDriver(device,async()=>transport);await driver.launch('app.test');const observation=await driver.observe({screenshot:false});
 assert.equal(observation.elements[1]!.password,true);assert.equal(observation.elements[1]!.text,'');assert.equal(observation.elements[1]!.placeholder,'');assert.equal(observation.tree.includes(marker),false);await driver.close();
});
test('WDA secure parent state reaches child elements and blocks input mutations',async()=>{
 const marker='fixture-wda-private-value',parentMarker='fixture-wda-private-parent',ordinary='ordinary-wda-sibling';
 const tree={type:'Application',rect:{x:0,y:0,width:390,height:844},children:[
  {type:'Other',isPassword:'1',label:parentMarker,text:parentMarker,value:parentMarker,children:[{type:'TextField',rawIdentifier:'protected-child',isFocused:'1',label:marker,text:marker,value:marker,rawValue:marker,placeholderValue:marker,hint:marker,rect:{x:20,y:40,width:120,height:40}}]},
  {type:'StaticText',rawIdentifier:'ordinary',label:ordinary,text:ordinary,value:ordinary,hint:'ordinary-hint',rect:{x:20,y:100,width:120,height:30}}
 ]};
 const calls:{method:string;route:string;body:any}[]=[];
 const transport:WdaTransport={async call(method,route,body){calls.push({method,route,body});if(route==='/wda/locked')return{value:false};if(route==='/session')return{sessionId:'session',value:{}};if(route.includes('/activeAppInfo'))return{value:{bundleId:'app.test'}};if(route.includes('/source?'))return{value:tree};return{value:null};},async close(){}};
 const driver=new IosDriver(device,async()=>transport);await driver.launch('app.test');const observation=await driver.observe({screenshot:false});
 const child=observation.elements.find(element=>element.resourceId==='protected-child')!,sibling=observation.elements.find(element=>element.resourceId==='ordinary')!;
 assert.equal(child.password,true);assert.equal(child.editable,undefined);assert.equal(child.text,'');assert.equal(child.description,'');assert.equal(child.placeholder,'');assert.equal(child.hint,'');
 assert.equal(sibling.password,false);assert.equal(sibling.text,ordinary);assert.equal(sibling.hint,'ordinary-hint');assert.ok(!observation.tree.includes(marker));assert.ok(!observation.tree.includes(parentMarker));
 await assert.rejects(driver.act({type:'fill',observationId:observation.id,elementId:child.id,text:'new'},observation),/editable target/);
 assert.equal(calls.some(call=>call.method==='POST'&&(/\/clear$|\/value$|\/elements$/.test(call.route))),false);
 await driver.close();
});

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
