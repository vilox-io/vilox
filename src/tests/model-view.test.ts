import test from 'node:test';
import assert from 'node:assert/strict';
import {modelToolResult} from '../model-view.js';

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
