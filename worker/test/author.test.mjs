import test from'node:test';import assert from'node:assert/strict';import{mkdtemp,writeFile,mkdir,rm}from'node:fs/promises';import{tmpdir}from'node:os';import{join}from'node:path';import http from'node:http';
import{installRuntime,runtime,data,test as register,fixture,makeContext,op,parseFlow,flowToTS,hash,Locator}from'../dist/index.js';
function context(root,extra={}){const r={mode:'collect',root,tests:[],assets:{},currentFile:'case.vilox.ts',signal:new AbortController().signal,fenced:false,frozen:false,...extra};installRuntime(r);return r}
test('data matrix stays on frozen asset bytes after cwd changes',async()=>{const root=await mkdtemp(join(tmpdir(),'vilox-assets-'));try{await writeFile(join(root,'tiers.csv'),'tier,label\nbasic,"普通,会员"\npremium,高级会员\n');const r=context(root);const rows=data.csv('tiers.csv');register.each(rows)('tier $tier',{requires:{badge:'ui'},network:{scope:'profile',vars:row=>({tier:row.tier})}},async()=>{});assert.equal(r.tests.length,2);assert.deepEqual(r.tests[1].options.network.vars,{tier:'premium'});r.frozen=true;await writeFile(join(root,'tiers.csv'),'tier,label\nwrong,changed');assert.equal(data.csv('tiers.csv')[0].label,'普通,会员');r.assets['tiers.csv'].hash='wrong';assert.throws(()=>data.csv('tiers.csv'),/DEFINITION_MISMATCH/);assert.throws(()=>data.csv('../escape'),/inside workspace/)}finally{await rm(root,{recursive:true,force:true})}});
test('Flow rejects duplicate keys, aliases and unknown steps; export retains required checks',()=>{const r=context('/tmp');assert.throws(()=>parseFlow('case: a\ncase: b\nrequires: {}\nsteps: []'));assert.throws(()=>parseFlow('case: a\nrequires: {}\nsteps: [launch]\nunknown: true'));const source='case: greeting\nrequires: {name: ui}\nsteps: [launch]\n';assert.match(flowToTS(source),/"name": "ui"/);assert.equal(parseFlow(source).case,'greeting')});
test('fixture uses one setup, tears down in reverse order and reports closures',async()=>{const dir=await mkdtemp('/tmp/vilox-fixture-');const socket=join(dir,'op.sock');const calls=[];const server=http.createServer((req,res)=>{let body='';req.on('data',b=>body+=b);req.on('end',()=>{calls.push(JSON.parse(body).params.operation);res.setHeader('content-type','application/json');res.end('{"result":{}}')})});await new Promise(resolve=>server.listen(socket,resolve));try{const r=context(dir,{mode:'attempt',token:'isolated-token',socket,attemptId:'attempt',workspaceId:'w',frozen:true});const order=[];const reg={options:{requires:{}},row:{tier:'basic'}};const ctx=await makeContext(reg,{});const a=fixture('a',async(_,use)=>{order.push('setup-a');try{await use(1)}finally{order.push('cleanup-a')}});const b=fixture('b',async(_,use)=>{order.push('setup-b');try{await use(2)}finally{order.push('cleanup-b')}});assert.equal(await ctx.context.use(a),1);assert.equal(await ctx.context.use(a),1);assert.equal(await ctx.context.use(b),2);await ctx.cleanup();assert.deepEqual(order,['setup-a','setup-b','cleanup-b','cleanup-a']);assert.deepEqual(calls,['fixture.open','fixture.open','fixture.close','fixture.close']);assert.equal(r.context,undefined)}finally{await new Promise(resolve=>server.close(resolve));await rm(dir,{recursive:true,force:true})}});
test('unknown native op is never retried and fences later local inputs',async()=>{const dir=await mkdtemp('/tmp/vilox-fence-');const socket=join(dir,'op.sock');let requests=0;const server=http.createServer((req,res)=>{requests++;req.resume();req.on('end',()=>{res.setHeader('content-type','application/json');res.end('{"error":{"code":"INPUT_UNCERTAIN","message":"unknown","data":{"inputId":"one"}}}')})});await new Promise(resolve=>server.listen(socket,resolve));try{context(dir,{mode:'attempt',token:'test',socket,attemptId:'a',workspaceId:'w'});await assert.rejects(op('tap',{inputId:'one'}),/INPUT_UNCERTAIN/);await assert.rejects(op('type',{inputId:'two'}),/INPUT_FENCED/);assert.equal(requests,1);assert.equal(runtime().fenced,true)}finally{await new Promise(resolve=>server.close(resolve));await rm(dir,{recursive:true,force:true})}});
test('locator reuses the observation contract for count, text and actions',async()=>{
 const calls=[];const ctx={ui:{observe:async()=>({tree:[{id:'root',children:[{id:'greeting',text:'你好，林同学',children:[]}]}]}),tap:async selector=>{calls.push(['tap',selector]);return{settlement:'settled_ok'}},type:async(selector,text)=>{calls.push(['type',selector,text]);return{settlement:'settled_ok'}},wait:async selector=>{calls.push(['wait',selector]);return{}}}};
 const locator=new Locator(ctx,{id:'greeting'});assert.equal(await locator.count(),1);assert.equal(await locator.textContent(),'你好，林同学');await locator.click();await locator.fill('Vilox');await locator.waitFor();assert.equal(calls.length,3);assert.deepEqual(calls[0],['tap',{id:'greeting'}]);
});

test('project retries and timeout defaults enter the immutable registration hash',async()=>{const{finalizeRegistrations}=await import('../dist/index.js');const r=context('/tmp');register('defaults',{requires:{name:'ui'}},async()=>{});const before=r.tests[0].hash;finalizeRegistrations({run:{retry:{max:1},timeouts:{test:'3m'}}});assert.equal(r.tests[0].options.retry,1);assert.equal(r.tests[0].options.timeoutMs,180000);assert.notEqual(r.tests[0].hash,before);assert.throws(()=>finalizeRegistrations({run:{retry:{max:20}}}),/INVALID_PROJECT_RETRY_BUDGET/)});

test('invalid declared timeouts fail during collection instead of silently selecting a default',async()=>{const{finalizeRegistrations}=await import('../dist/index.js');context('/tmp');register('bad timeout',{requires:{},timeoutMs:0},async()=>{});assert.throws(()=>finalizeRegistrations({}),/INVALID_TEST_TIMEOUT/);context('/tmp');assert.throws(()=>finalizeRegistrations({run:{timeouts:{inputSettle:'0s'}}}),/INVALID_INPUT_SETTLEMENT_BUDGET/)});

test('an omitted project policy freezes the established budgets for every author kind',async()=>{
 const{finalizeRegistrations,flowOptions,parseFlow}=await import('../dist/index.js');
 const r=context('/tmp');register('flow defaults',flowOptions(parseFlow('case: defaults\nrequires: {}\nsteps:\n  - launch\n')),async()=>{});
 const config={};finalizeRegistrations(config);
 assert.equal(r.tests[0].options.timeoutMs,180000);assert.equal(r.tests[0].options.retry,0);
 assert.equal(config.run.timeouts.inputSettle,'20s');
 assert.equal(config.run.timeouts.lifecycleSettle,'3m');
 assert.throws(()=>finalizeRegistrations({run:'invalid'}),/INVALID_PROJECT_RUN_POLICY/);
});

test('lifecycle and UI settlement budgets freeze independently and reject invalid declarations',async()=>{
 const{finalizeRegistrations}=await import('../dist/index.js');
 context('/tmp');const config={run:{timeouts:{inputSettle:'10s',lifecycleSettle:'2m'}}};finalizeRegistrations(config);
 assert.equal(config.run.timeouts.inputSettle,'10s');assert.equal(config.run.timeouts.lifecycleSettle,'2m');
 for(const invalid of ['0s','6m','',null,0,false]) {
  context('/tmp');assert.throws(()=>finalizeRegistrations({run:{timeouts:{lifecycleSettle:invalid}}}),/INVALID_LIFECYCLE_SETTLEMENT_BUDGET/);
 }
 for(const invalid of ['',null,0,false]) {
  context('/tmp');assert.throws(()=>finalizeRegistrations({run:{timeouts:{inputSettle:invalid}}}),/INVALID_INPUT_SETTLEMENT_BUDGET/);
 }
});
