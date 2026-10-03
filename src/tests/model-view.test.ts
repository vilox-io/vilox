import test from 'node:test';
import assert from 'node:assert/strict';
import {modelToolResult,observationChanges,observationToolChanges} from '../model-view.js';

test('task MCP view preserves every semantic target and tri-state evidence without changing archived data',()=>{
 const observation:any={id:'obs',appId:'tv.danmaku.bili',tree:'runs/run/obs.xml',screenshot:'runs/run/obs.png',treeError:undefined,totalElements:2,elements:[
  {id:'17',parentId:'12',nativeId:'native/17',packageName:'tv.danmaku.bili',windowId:3,className:'android.widget.EditText',resourceId:'search',text:'',description:'',bounds:[1,2,3,4],clickable:true,scrollable:false,editable:true,enabled:true,visible:true,focused:false,checked:false,selected:false,password:false},
  {id:'18',parentId:'12',nativeId:'native/18',packageName:'tv.danmaku.bili',windowId:3,className:'android.widget.Button',resourceId:'submit',text:'Search',description:'',bounds:[5,6,7,8],clickable:true,scrollable:false,editable:false,enabled:false,visible:true,focused:false,checked:false,selected:false,password:false},
 ]};
 const full={run:{id:'run'},observation};
 for(const method of ['session.start','session.case','session.act','session.batch','session.recover']){
  const projected=modelToolResult(method,full);
  assert.equal(projected.observation.view,'semantic');
  assert.equal(projected.observation.elements.length,2);
  assert.equal(projected.observation.elements[0].text,'');
  assert.equal(projected.observation.elements[0].editable,true);
  assert.equal(projected.observation.elements[1].enabled,false);
  assert.equal(projected.observation.elements[0].parentId,'12');
  assert.equal(projected.observation.elements[0].windowId,3);
  assert.equal(projected.observation.tree,'runs/run/obs.xml');
  assert.equal(projected.observation.screenshot,'runs/run/obs.png');
  assert.equal('nativeId' in projected.observation.elements[0],false);
 }
 assert.equal(modelToolResult('session.observe',observation).elements[1].text,'Search');
 assert.equal(modelToolResult('session.observe',observation,'full'),observation);
 assert.equal(modelToolResult('session.case',full,'full'),full);
 assert.equal(observation.elements[0].nativeId,'native/17');
});

test('semantic model output retains unavailable native text instead of implying a proven empty value',()=>{
 const observation={elements:[{id:'input',className:'TextInput',resourceId:'input',text:'',textAvailable:false,editable:true}]};
 const result=modelToolResult('session.observe',observation);
 assert.equal(result.elements[0].textAvailable,false);assert.equal(result.elements[0].text,'');
});


test('standalone act receipts use the semantic projection without needing an observation wrapper',()=>{
 const observation={id:'fresh',tree:'runs/r/fresh.json',treeErrorCode:'HELPER_CONNECTION_CLOSED',elements:[{id:'e',nativeId:'private',text:'open',enabled:false,visible:true}]};
 const result=modelToolResult('session.act',observation);
 assert.equal(result.view,'semantic');assert.equal(result.id,'fresh');assert.equal(result.treeErrorCode,'HELPER_CONNECTION_CLOSED');
 assert.equal(result.elements[0].enabled,false);assert.equal('nativeId'in result.elements[0],false);
 assert.equal(modelToolResult('session.act',observation,'full'),observation);
});

function screen(id:string){return{id,deviceId:'phone',appId:'app.fixture',width:100,height:200,rotation:0,tree:`runs/r/${id}.json`,screenshot:`runs/r/${id}.png`,treeComplete:true,elements:Array.from({length:100},(_,index)=>({id:'node-'+index,text:'Current item '+index,resourceId:'item-'+index,className:'Button',bounds:[0,index,100,index+1],clickable:true,enabled:true,visible:true}))};}

test('incremental output reconstructs the exact current published view and preserves evidence',()=>{
 const previous=screen('before'),current=screen('after');
 current.elements[5]!.text='Changed';current.elements.splice(10,1);current.elements.push({...previous.elements[10]!,id:'added'});current.elements.reverse();
 const saved=JSON.stringify(current),delta=observationChanges(current,previous,previous.id);
 assert.equal(delta.changes.mode,'delta');assert.equal(delta.changes.publishedElementsChanged,true);
 assert.deepEqual(delta.changes.removedFromViewElementIds,['node-10']);
 const nodes=new Map(modelToolResult('session.observe',previous).elements.map((e:any)=>[e.id,e]));
 for(const key of delta.changes.removedFromViewElementIds)nodes.delete(key);
 for(const node of delta.elements)nodes.set(node.id,node);
 assert.deepEqual(delta.changes.elementOrder.map((key:string)=>nodes.get(key)),modelToolResult('session.observe',current).elements);
 assert.equal(delta.tree,current.tree);assert.equal(delta.screenshot,current.screenshot);assert.equal(JSON.stringify(current),saved);
 assert.ok(Buffer.byteLength(JSON.stringify(delta))<Buffer.byteLength(JSON.stringify(modelToolResult('session.observe',current))));
 for(const method of ['session.observe','session.act'])assert.deepEqual(modelToolResult(method,delta),delta);
 const batch=observationToolChanges('session.batch',{status:'paused',completedSteps:1,pendingReviewCheckIds:['visual'],observation:current},previous,previous.id);
 assert.equal(batch.status,'paused');assert.deepEqual(batch.pendingReviewCheckIds,['visual']);assert.equal(batch.observation.view,'changes');
 assert.deepEqual(modelToolResult('session.batch',batch),batch);
});

test('unchanged semantic output still carries the new screenshot and does not declare an action effect or verdict',()=>{
 const previous=screen('before'),current=screen('after'),delta=observationChanges(current,previous,previous.id);
 assert.equal(delta.changes.mode,'delta');assert.equal(delta.changes.publishedElementsChanged,false);assert.deepEqual(delta.elements,[]);
 assert.equal(delta.screenshot,'runs/r/after.png');assert.equal(delta.id,'after');assert.equal('verdict'in delta,false);
});

test('missing baselines, unavailable trees and changed contexts return complete views',()=>{
 const previous=screen('before'),current=screen('after');
 for(const [baseline,key] of [[undefined,'before'],[previous,undefined],[previous,'other']] as const)assert.equal(observationChanges(current,baseline,key).changes.mode,'full');
 for(const field of ['deviceId','appId','width','height','rotation','treeScope','visibilityModel']){
  const changed:any={...current,[field]:['width','height','rotation'].includes(field)?999:'other'};
  assert.equal(observationChanges(changed,previous,'before').changes.reason,'context_changed');
 }
 for(const changed of [{...current,treeError:'closed'},{...current,tree:undefined}])assert.equal(observationChanges(changed,previous,'before').changes.reason,'semantic_evidence_unavailable');
 const duplicated={...current,elements:[current.elements[0],current.elements[0]]};
 assert.equal(observationChanges(duplicated,previous,'before').changes.reason,'ambiguous_element_ids');
});

test('an incremental response that would be larger uses the full view',()=>{
 const previous={...screen('before'),elements:[]},current={...screen('after'),elements:[]};
 assert.equal(observationChanges(current,previous,'before').changes.reason,'delta_not_smaller');
 assert.equal(observationToolChanges('session.batch',{status:'paused',observationError:'unavailable'},previous,'before').observation,undefined);
});
