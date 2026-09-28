import test from 'node:test';
import assert from 'node:assert/strict';
import {IosSimulatorDriver} from '../ios-simulator.js';
import type {Device} from '../contracts.js';

const device:Device={id:'ios-sim',name:'iPhone Simulator',platform:'ios',kind:'simulator',status:'device'};
const tree=(x=10)=>({type:'Application',label:'',identifier:'',enabled:true,frame:{x:0,y:0,width:400,height:800},children:[{type:'Button',label:'Open',identifier:'open',enabled:true,frame:{x,y:100,width:80,height:40},children:[]}]});

test('iOS semantic tap uses a fresh matching tree without a screenshot',async()=>{
  const commands:string[]=[];
  const bridge={request:async(command:string)=>{
    commands.push(command);
    if(command==='snapshot')return{ok:true,bundleId:'app.test',width:400,height:800,tree:tree()};
    return{ok:true};
  }};
  const driver=new IosSimulatorDriver(device,async()=>bridge);
  await driver.launch('app.test');
  const observation=await driver.observe({screenshot:false});
  assert.equal(observation.elements.some(e=>e.className==='Button'&&e.description==='Open'),true);
  const target=observation.elements.find(e=>e.resourceId==='open')!;
  await driver.act({type:'tap',observationId:observation.id,elementId:target.id},observation);
  assert.deepEqual(commands,['launch','snapshot','snapshot','tap']);
});

test('iOS rejects a moved semantic target before dispatching a tap',async()=>{
  let reads=0,taps=0;
  const bridge={request:async(command:string)=>{
    if(command==='snapshot')return{ok:true,bundleId:'app.test',width:400,height:800,tree:tree(reads++?100:10)};
    if(command==='tap')taps++;
    return{ok:true};
  }};
  const driver=new IosSimulatorDriver(device,async()=>bridge);
  await driver.launch('app.test');
  const observation=await driver.observe({screenshot:false});
  const target=observation.elements.find(e=>e.resourceId==='open')!;
  await assert.rejects(driver.act({type:'tap',observationId:observation.id,elementId:target.id},observation),/moved or is ambiguous/);
  assert.equal(taps,0);
});

test('iOS fill verifies clear and Unicode value on separate snapshots',async()=>{
 let value='old';const commands:string[]=[];
 const bridge={request:async(command:string,payload:Record<string,unknown>={})=>{
  commands.push(command);if(command==='clear')value='';if(command==='fill_text')value=String(payload.text);
  if(command==='snapshot')return{ok:true,bundleId:'app.test',width:400,height:800,tree:{...tree(),children:[{type:'TextField',identifier:'input',enabled:true,value,frame:{x:10,y:100,width:100,height:40},children:[]}]}};
  return{ok:true};
 }};
 const driver=new IosSimulatorDriver(device,async()=>bridge);await driver.launch('app.test');const obs=await driver.observe({screenshot:false});
 await driver.act({type:'fill',observationId:obs.id,elementId:obs.elements.find(e=>e.resourceId==='input')!.id,text:'广告测试'},obs);
 assert.deepEqual(commands.slice(-4),['clear','snapshot','fill_text','snapshot']);assert.equal(value,'广告测试');
});

test('iOS target disappearing after clear prevents the typing phase',async()=>{
 let cleared=false;const commands:string[]=[];
 const bridge={request:async(command:string)=>{
  commands.push(command);if(command==='clear')cleared=true;
  if(command==='snapshot')return{ok:true,bundleId:'app.test',width:400,height:800,tree:{...tree(),children:cleared?[]:[{type:'TextField',identifier:'input',enabled:true,value:'old',frame:{x:10,y:100,width:100,height:40},children:[]}]}};
  return{ok:true};
 }};
 const driver=new IosSimulatorDriver(device,async()=>bridge);await driver.launch('app.test');const obs=await driver.observe({screenshot:false});
 await assert.rejects(driver.act({type:'fill',observationId:obs.id,elementId:obs.elements.find(e=>e.resourceId==='input')!.id,text:'new'},obs),/target changed/);assert.equal(commands.includes('fill_text'),false);
});

test('recovery never starts a replacement iOS Runner when its transport is gone',async()=>{
 let created=false;const driver=new IosSimulatorDriver({id:'recovery-missing',name:'fixture',platform:'ios',kind:'simulator',status:'device'},async()=>{created=true;throw Error('must not start')});
 await assert.rejects(driver.reconnect('app.test'),/Runner/);assert.equal(created,false);
});
