import test from "node:test";
import assert from "node:assert/strict";
import {nativeHost,nativeOutcome} from "./native-host.mjs";
const reply={checkpointId:"paused-operation",mode:"step",allowed:true};
test("debug checkpoints gate one SDK operation and cleanup never waits for a human",async()=>{
 await nativeHost(async(context,calls,state)=>{
  state.debug=true;
  await context.app.getByTestId("button").tap();
  state.execution.phase="afterEach";
  await context.app.terminate();
  assert.deepEqual(calls.map(call=>call.operation),["debug.checkpoint","native.action","terminate"]);
  assert.equal(calls[0].params.operation,"native.action");
  assert.deepEqual(calls[0].params.params.selector,{id:"button"});
 },request=>request.operation==="debug.checkpoint"?reply:request.operation==="terminate"?{settlement:"settled_ok"}:nativeOutcome(request));
});
test("cancellation after a debug reply prevents the paused input from dispatching",async()=>{
 let abort;
 await nativeHost(async(context,calls,state,controller)=>{
  state.debug=true;abort=()=>controller.abort();
  await assert.rejects(context.app.getByTestId("button").tap(),{code:"CANCELLED"});
  assert.deepEqual(calls.map(call=>call.operation),["debug.checkpoint"]);
  assert.equal(state.fenced,false,"no native input was sent");
 },request=>{assert.equal(request.operation,"debug.checkpoint");abort();return reply;});
});

test("cancelling one read also retires its debug gate without dispatching or cancelling the attempt",async()=>{
 let entered,closed;const began=new Promise(resolve=>entered=resolve),retired=new Promise(resolve=>closed=resolve);
 await nativeHost(async(context,calls,state)=>{
  state.debug=true;
  const controller=new AbortController(),reason=new Error("reader cancelled");
  const read=context.net.observe({match:{path:"/pending"}},{signal:controller.signal});
  await began;controller.abort(reason);await assert.rejects(read,error=>error===reason);await retired;
  assert.equal(state.signal.aborted,false);assert.equal(state.fenced,false);
  assert.deepEqual(calls.map(call=>call.operation),["debug.checkpoint"]);
 },async(request,req,res)=>{assert.equal(request.operation,"debug.checkpoint");entered();await new Promise(resolve=>res.on("close",()=>{closed();resolve()}));return undefined});
});

test("debug dispatch retains the exact reviewed parameters while author objects change",async()=>{
 let entered,resume;const began=new Promise(resolve=>entered=resolve),release=new Promise(resolve=>resume=resolve);
 await nativeHost(async(context,calls,state)=>{
  state.debug=true;
  const body={value:"reviewed"};const posted=context.backend.post("/example",body);
  await began;body.value="changed while paused";resume();await posted;
  assert.deepEqual(calls.map(call=>call.operation),["debug.checkpoint","backend"]);
  assert.deepEqual(calls[0].params.params.body,{value:"reviewed"});
  assert.deepEqual(calls[1].params.body,{value:"reviewed"});
 },async request=>{
  if(request.operation==="debug.checkpoint"){entered();await release;return reply}
  assert.equal(request.operation,"backend");return {value:"accepted"};
 });
});
