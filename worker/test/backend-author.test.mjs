import test from 'node:test';
import assert from 'node:assert/strict';
import {expect} from '../dist/index.js';
import {nativeHost} from './native-host.mjs';

test('backend calls preserve explicit origin selection and omission through the canonical operation contract',async()=>{
 await nativeHost(async(context,calls)=>{
  await context.backend.get('/state');
  await context.backend.get('/state',{origin:'http://one.test'});
  await context.backend.post('/users',{name:'Ω🙂'},{origin:'http://two.test'});
  await context.backend.delete('/users/1',{origin:'http://two.test'});
  await expect.backend('state','/state',{origin:'http://one.test'}).toEqual({ready:true});
  assert.deepEqual(calls.map(call=>call.params),[
   {method:'GET',path:'/state'},
   {method:'GET',path:'/state',origin:'http://one.test'},
   {method:'POST',path:'/users',body:{name:'Ω🙂'},origin:'http://two.test'},
   {method:'DELETE',path:'/users/1',origin:'http://two.test'},
   {obligationId:'state',path:'/state',expected:{ready:true},origin:'http://one.test'},
  ]);
 },()=>({ready:true}));
});
