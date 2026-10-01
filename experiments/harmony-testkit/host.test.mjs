import test from 'node:test';
import assert from 'node:assert/strict';
import {createServer,createConnection} from 'node:net';
import {HarmonyHapControl,HarmonyRunnerWire} from '../../packages/device/experimental-dist/harmony-runner.js';
import {evaluateCondition} from '../../packages/device/dist/condition.js';

test('experimental TestKit rejects durations it cannot honor before a native request',()=>{
  const control=new HarmonyHapControl('fixture','simulator');
  assert.throws(()=>control.longClick('app.test',100,100,700,400,800),/at least 1500 ms/);
});

test('experimental TestKit point actions carry observed display geometry',async()=>{
  const control=new HarmonyHapControl('fixture','simulator');
  const requests=[];
  control.runner={request:async(op,fields)=>{requests.push({op,fields});return{id:1,ok:true};}};
  await control.click('app.test',120,240,400,800);
  await control.swipe('app.test',120,600,120,200,500,400,800);
  assert.deepEqual(requests,[
    {op:'tapPoint',fields:{bundle:'app.test',x:120,y:240,expectedWidth:400,expectedHeight:800}},
    {op:'swipe',fields:{bundle:'app.test',x:120,y:600,x2:120,y2:200,durationMs:500,expectedWidth:400,expectedHeight:800}}
  ]);
});

test('experimental TestKit absence proof requires an exact native query in the foreground App',async()=>{
  const control=new HarmonyHapControl('fixture','simulator'),calls=[];
  control.runner={request:async(op,fields)=>{calls.push({op,fields});return{id:1,ok:true,found:false};}};
  assert.equal(await control.absent('app.test',{text:'missing'}),true);
  assert.deepEqual(calls,[{op:'query',fields:{bundle:'app.test',by:'text',value:'missing'}}]);
  assert.equal(await control.absent('app.test',{text:'missing',within:{text:'card'}}),false);
  assert.equal(await control.absent('app.test',{text:'missing',className:'Text'}),false);
  assert.equal(calls.length,1,'unsupported selectors must not claim a native absence proof');
  const observation={elements:[],width:100,height:100,treeComplete:false,absenceProof:{source:'uitest-native-query',selector:{text:'missing'}}};
  assert.equal(evaluateCondition(observation,{selector:{text:'missing'},state:'absent'}).status,'matched');
  assert.equal(evaluateCondition(observation,{selector:{text:'other'},state:'absent'}).status,'inconclusive');
});

async function wireFixture(reply){
  const peers=new Set();
  const server=createServer(socket=>{
    peers.add(socket);
    socket.once('data',bytes=>reply(socket,JSON.parse(bytes.toString('utf8').trim())));
  });
  await new Promise(resolve=>server.listen(0,'127.0.0.1',resolve));
  const socket=createConnection({host:'127.0.0.1',port:server.address().port});
  await new Promise(resolve=>socket.once('connect',resolve));
  const wire=new HarmonyRunnerWire(socket,'test-token');
  return{wire,close:async()=>{wire.close();for(const peer of peers)peer.destroy();await new Promise(resolve=>server.close(resolve));}};
}

test('experimental HAP wire accepts fragmented JSON-line responses and rejects concurrent requests',async()=>{
  const f=await wireFixture((socket,request)=>{const bytes=Buffer.from(JSON.stringify({id:request.id,ok:true,protocol:1})+'\n');socket.write(bytes.subarray(0,7));setImmediate(()=>socket.write(bytes.subarray(7)));});
  try{const pending=f.wire.request('health');await assert.rejects(f.wire.request('query'),/Concurrent/);assert.deepEqual(await pending,{id:1,ok:true,protocol:1});}finally{await f.close();}
});

test('experimental HAP lost response poisons the transport rather than replaying a mutation',async()=>{
  let calls=0;const f=await wireFixture(()=>{calls++;});
  try{await assert.rejects(f.wire.request('tapPoint',{},20),/outcome unknown/);await assert.rejects(f.wire.request('tapPoint'),/explicit recovery/);assert.equal(calls,1);}finally{await f.close();}
});

test('experimental HAP wrong response identity closes the channel',async()=>{
  const f=await wireFixture(socket=>socket.write('{"id":99,"ok":true}\n'));
  try{await assert.rejects(f.wire.request('health'),/identity mismatch/);await assert.rejects(f.wire.request('health'),/explicit recovery/);}finally{await f.close();}
});

test('experimental HAP rejects an action without retrying it',async()=>{
  let calls=0;const f=await wireFixture((socket,request)=>{calls++;socket.write(JSON.stringify({id:request.id,ok:false,error:'Target moved'})+'\n');});
  try{await assert.rejects(f.wire.request('tap'),/Target moved/);assert.equal(calls,1);}finally{await f.close();}
});
