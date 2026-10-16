import assert from 'node:assert/strict';
import test from 'node:test';
import {createServer} from 'node:http';
import {encodePng} from '@vilox/device/integration';
import {CaseSchema,ProjectSchema,TestRequestSchema,WrightCorePolicy,modelObservation,boundedModelContext,type ModelConfig} from '@vilox/wright';
import {ConfiguredModelProvider,modelProvider,ModelOutputError} from '../model.js';
import {createModelTransport,modelFailureUsage,resolveModelProxySettings} from '../model-transport.js';
import {ModelBudgetLedger,ModelBudgetError,requestSize} from '../model-budget.js';
import {preparePlannerRequest,decodePlannerDecision} from '../model-adapters/visual-planner.js';
import {parsePlannerCall,PlannerSyntaxError} from '../model-adapters/call-parser.js';

const png=encodePng(100,200,Buffer.alloc(100*200*4,255));
const observation=modelObservation({id:'obs_model',deviceId:'fixture',appId:'dev.vilox.demo',at:new Date().toISOString(),width:100,height:200,tree:'{}',treeComplete:true,screenshot:png.toString('base64'),elements:[
 {id:'scroll',resourceId:'list',className:'ScrollView',text:'',description:'',bounds:[0,50,100,200],scrollable:true,clickable:false,visible:true,enabled:true},
 {id:'submit',parentId:'scroll',resourceId:'submit',className:'Button',text:'Submit',description:'',bounds:[20,120,80,160],clickable:true,visible:true,enabled:true},
 {id:'input',resourceId:'name',className:'TextInput',text:'',description:'Name',bounds:[10,10,90,40],clickable:true,editable:true,focused:true,visible:true,enabled:true},
]});
const project=ProjectSchema.parse({id:'model',name:'Model',appId:'dev.vilox.demo',platform:'android',updatedAt:new Date().toISOString()});
const input={project,goal:'Submit the form',constraints:[],observation,history:[{action:{type:'back'},outcome:'completed' as const,result:{actorOnlyMarker:'do-not-share-with-reviewer'}}],remainingDecisions:3,remainingActions:4,profileInstructions:[]};
const request={instructions:'Return JSON',content:[{type:'input_text' as const,text:'A local fixture'}],maxOutputTokens:512};

await test('model proxy settings prefer explicit process values and preserve loopback bypass',()=>{
 const system={HTTP_PROXY:'http://system-http:8080/',HTTPS_PROXY:'http://system-https:8443/',NO_PROXY:'localhost,127.0.0.1,::1'};
 assert.deepEqual(resolveModelProxySettings(system,{}),{httpProxy:system.HTTP_PROXY,httpsProxy:system.HTTPS_PROXY,noProxy:system.NO_PROXY});
 assert.deepEqual(resolveModelProxySettings(system,{HTTPS_PROXY:'http://explicit:9443/',NO_PROXY:'fixture.local'}),{httpProxy:system.HTTP_PROXY,httpsProxy:'http://explicit:9443/',noProxy:'fixture.local'});
 assert.deepEqual(resolveModelProxySettings({},{}),undefined);
});

await test('one GPT or Claude configuration carries images across roles without leaking actor context into review',async()=>{
 const calls:{url:string;body:any;headers:any}[]=[];
 const server=createServer(async(req,res)=>{
  let raw='';for await(const chunk of req)raw+=chunk;const body=JSON.parse(raw);calls.push({url:req.url!,body,headers:req.headers});
  const instructions=body.instructions??body.system??body.messages?.[0]?.content;
  const reviewing=String(instructions).includes('independently review');
  const text=JSON.stringify(reviewing?{observationId:observation.id,verdict:'passed',reason:'Visible fixture',evidence:'The current frame'}:{status:'done',summary:'Fixture completion suggestion'});
  res.setHeader('Content-Type','application/json');res.end(JSON.stringify(req.url?.endsWith('/messages')?{stop_reason:'end_turn',content:[{type:'text',text}],usage:{input_tokens:10,cache_read_input_tokens:2,cache_creation_input_tokens:3,output_tokens:5}}:req.url?.endsWith('/chat/completions')?{choices:[{finish_reason:'stop',message:{content:text}}],usage:{prompt_tokens:15,completion_tokens:5}}:{id:'response',object:'response',status:'completed',output:[{type:'message',id:'m',role:'assistant',status:'completed',content:[{type:'output_text',text,annotations:[]}]}],usage:{input_tokens:15,output_tokens:5,input_tokens_details:{cached_tokens:2}}}));
 });
 await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));const address=server.address();if(!address||typeof address==='string')throw Error('address');
 const variable='VILOX_MODEL_RUNTIME_TEST_KEY',previous=process.env[variable];process.env[variable]='synthetic-key';
 try{
  for(const provider of ['openai','openai-chat','anthropic']){
   const configured=ProjectSchema.parse({...project,model:{provider,model:'configured-model',baseUrl:`http://127.0.0.1:${address.port}/v1`,apiKeyEnv:variable,maxOutputTokens:1024}}),model=modelProvider(configured,new WrightCorePolicy())!;
   assert.ok(Object.values(model.identities!).every(identity=>identity?.model==='configured-model'));
   assert.equal((await model.decide({...input,project:configured})).status,'done');assert.equal(model.telemetry?.()?.inputTokens,15);
   const actor=calls.at(-1)!;assert.ok(JSON.stringify(actor.body).includes(png.toString('base64')));assert.ok(JSON.stringify(actor.body).includes('do-not-share-with-reviewer'));
   assert.equal((await model.review!({project,expectation:'Fixture',observation})).verdict,'passed');const reviewer=calls.at(-1)!;assert.equal(JSON.stringify(reviewer.body).includes('do-not-share-with-reviewer'),false);assert.ok(JSON.stringify(reviewer.body).includes(png.toString('base64')));assert.equal(model.telemetry?.()?.usageStatus,'known');
  }
  const bearer=new ConfiguredModelProvider({...project.model,provider:'anthropic',model:'claude-compatible',apiKeyEnv:variable,authentication:'bearer',maxOutputTokens:512,baseUrl:`http://127.0.0.1:${address.port}/v1`},new WrightCorePolicy());
  await bearer.decide(input);assert.equal(calls.at(-1)!.headers.authorization,'Bearer synthetic-key');assert.equal(calls.at(-1)!.headers['x-api-key'],undefined);
 }finally{if(previous===undefined)delete process.env[variable];else process.env[variable]=previous;server.closeAllConnections();await new Promise<void>(resolve=>server.close(()=>resolve()));}
});

await test('model admission reserves the last request and concurrent calls before dispatch, retaining unmetered exposure',async()=>{
 const config:ModelConfig={provider:'openai-chat',model:'fixture',apiKeyEnv:'UNUSED',maxOutputTokens:512},payload={messages:[{role:'user',content:'hello'}]},inputUpper=requestSize(payload).textTokenUpperBound;
 const ledger=new ModelBudgetLedger({maxTotalTokens:inputUpper+512});
 const first=ledger.reserve(config,payload,512);assert.throws(()=>ledger.reserve(config,payload,512),ModelBudgetError);
 ledger.settle(first,{usageStatus:'known',usageComplete:true,inputTokens:2,outputTokens:3});
 const second=ledger.reserve(config,payload,500);ledger.settle(second,{usageStatus:'unavailable',usageComplete:false});assert.equal(ledger.unsettled(second)?.tokens,inputUpper+500);assert.throws(()=>ledger.reserve(config,payload,30),ModelBudgetError);
 assert.throws(()=>new ModelBudgetLedger({maxCostUsd:1}),/pricing/);
 const priced=new ModelBudgetLedger({maxCostUsd:(inputUpper+512)/1e6,pricing:{inputUsdPerMillion:1,outputUsdPerMillion:1}}),pending=priced.reserve(config,payload,512);
 assert.throws(()=>priced.reserve(config,payload,512),/cost allowance/);priced.settle(pending);assert.equal(priced.snapshot().unmeteredCalls,1);assert.ok(priced.unsettled(pending)?.costUpperBoundUsd!>0);
 const partial=new ModelBudgetLedger({maxCostUsd:.01,pricing:{inputUsdPerMillion:1,outputUsdPerMillion:1}}),partialRequest=partial.reserve(config,payload,100);
 assert.throws(()=>partial.settle(partialRequest,{usageStatus:'unavailable',usageComplete:false,inputTokens:20000}),/exceeded/);assert.ok(partial.snapshot().accountedCostUpperBoundUsd!>=.02);assert.ok(partial.unsettled(partialRequest)?.costUpperBoundUsd!>=.02);assert.throws(()=>partial.reserve(config,payload,100),/further model calls/);
 const imagePayload={messages:[{role:'user',content:[{type:'image_url',image_url:{url:'data:image/png;base64,'+png.toString('base64')}}]}]};
 assert.throws(()=>new ModelBudgetLedger({maxInputTokens:10000}).reserve(config,imagePayload,512),/Image token ceilings/);
 assert.throws(()=>new ModelBudgetLedger({maxCostUsd:1,pricing:{inputUsdPerMillion:1,outputUsdPerMillion:1}}).reserve(config,imagePayload,512),/image ceiling/);
 const unconstrained=new ModelBudgetLedger(),unknown=unconstrained.reserve(config,imagePayload,512);unconstrained.settle(unknown);assert.equal(unconstrained.unsettled(unknown)?.tokens,undefined);assert.equal(unconstrained.snapshot().accountedTokens,undefined);
 let dispatched=0;const server=createServer((_,res)=>{dispatched++;res.end('{}');});await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));const address=server.address();if(!address||typeof address==='string')throw Error('address');
 try{
  const transport=createModelTransport({...config,baseUrl:`http://127.0.0.1:${address.port}/v1`},()=> 'synthetic',{budget:new ModelBudgetLedger({maxInputTokens:1})});
  await assert.rejects(transport(request),(error:unknown)=>{assert.ok(error instanceof ModelBudgetError);assert.equal(modelFailureUsage(error)?.inputTokens,0);return true;});assert.equal(dispatched,0);
 }finally{await new Promise<void>(resolve=>server.close(()=>resolve()));}
});

await test('optional GUI protocols parse one action and bind it to the current pixels or a unique semantic target',()=>{
 for(const family of ['ui-tars','auto-glm'] as const){
  const adapter={family,coordinates:'normalized-1000' as const},prepared=preparePlannerRequest(input,adapter);
  const raw=family==='ui-tars'?"Thought: Submit once\nAction: click(start_box='(500,700)')":'<think>Submit once</think><answer>do(action="Tap",element=[500,700])</answer>';
  const decision=decodePlannerDecision(raw,input,adapter,prepared.prepared);assert.equal(decision.status,'action');if(decision.status==='action'){assert.equal(decision.action.type,'tap_visual');if(decision.action.type==='tap_visual'){assert.equal(decision.action.imageHash,observation.imageHash);assert.equal(decision.action.x,.5);assert.equal(decision.action.y,.7);}}
  const typing=decodePlannerDecision(family==='ui-tars'?"type(content='a\\\'b\\n')":'do(action="Type",text="a\\\"b\\n")',input,adapter,prepared.prepared);assert.equal(typing.status,'action');if(typing.status==='action'){assert.equal(typing.action.type,'fill');if(typing.action.type==='fill')assert.deepEqual(typing.action.selector,{resourceId:'name'});}
  const done=decodePlannerDecision(family==='ui-tars'?"finished(content='Done')":'finish(message="Done")',input,adapter,prepared.prepared);assert.deepEqual(done,{status:'done',summary:'Done'});assert.equal('verdict'in done,false);
  const ambiguous={...input,observation:{...observation,elements:[...observation.elements,{...observation.elements[2]!,id:'second',resourceId:'another-input'}]}};
  assert.throws(()=>decodePlannerDecision(family==='ui-tars'?"type(content='value')":'do(action="Type",text="value")',ambiguous,adapter,prepared.prepared),PlannerSyntaxError);
  assert.throws(()=>decodePlannerDecision(family==='ui-tars'?"click(start_box='(1001,700)')":'do(action="Tap",element=[1001,700])',input,adapter,prepared.prepared),PlannerSyntaxError);
 }
 for(const raw of ["click(start_box='(1,2)');process.exit()",'do(action="Type",text=__import__("os"))','click(start_box=[1,2],start_box=[3,4])'])assert.throws(()=>parsePlannerCall(raw),PlannerSyntaxError);
 const adapter={family:'auto-glm' as const,coordinates:'normalized-1000' as const},prepared=preparePlannerRequest(input,adapter);
 const unsupported=decodePlannerDecision('do(action="Launch",app="another-app")',input,adapter,prepared.prepared);assert.equal(unsupported.status,'blocked');
 const history=Array.from({length:30},(_,index)=>({action:{type:'fill',selector:{resourceId:'field_'+index},text:String(index)},outcome:'completed' as const})),bounded=boundedModelContext(project,observation,history);
 const continued=preparePlannerRequest({...input,...bounded},adapter),task=JSON.parse(continued.content[0]!.text!.split('Task and current evidence:\n').at(-1)!);
 assert.equal(task.history.length,8);assert.equal(task.context.ledger.length,30);assert.equal(task.context.ledger[0].action.selector.resourceId,'field_0');
});

await test('visual provider parameters follow explicit serving dialects without switching API formats',async()=>{
 const bodies:any[]=[];const server=createServer(async(req,res)=>{let raw='';for await(const chunk of req)raw+=chunk;bodies.push(JSON.parse(raw));res.setHeader('Content-Type','application/json');res.end(JSON.stringify({choices:[{finish_reason:'stop',message:{content:'{"bbox_2d":[100,100,300,300]}'}}]}));});
 await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));const address=server.address();if(!address||typeof address==='string')throw Error('address');
 try{
  const config:ModelConfig={provider:'openai-chat',model:'explicit-model',baseUrl:`http://127.0.0.1:${address.port}/v1`,apiKeyEnv:'UNUSED',maxOutputTokens:512};
  const transport=createModelTransport(config,()=> 'synthetic');
  await transport({...request,format:{type:'text'},visionRequest:{qwen:{parameterLocation:'chat-template',thinking:{enabled:true},preserveThinking:false,reasoningEffort:'xhigh'}}});
  assert.deepEqual(bodies[0].chat_template_kwargs,{enable_thinking:true,preserve_thinking:false});assert.equal(bodies[0].reasoning_effort,'xhigh');assert.equal('enable_thinking'in bodies[0],false);assert.equal('response_format'in bodies[0],false);
  await transport({...request,visionRequest:{doubao:{thinking:{enabled:true},reasoningEffort:'high'}}});assert.deepEqual(bodies[1].thinking,{type:'enabled'});assert.equal(bodies[1].reasoning_effort,'high');
  await assert.rejects(createModelTransport({...config,provider:'anthropic'},()=> 'synthetic')({...request,visionRequest:{doubao:{thinking:{enabled:true}}}}),/declared openai-chat/);assert.equal(bodies.length,2);
 }finally{server.closeAllConnections();await new Promise<void>(resolve=>server.close(()=>resolve()));}
});

await test('successful HTTP responses with malformed model output cannot echo credentials or unknown keys through diagnostics',async()=>{
 const secret='synthetic-semantic-secret',credential='synthetic-provider-key',texts=[secret,JSON.stringify({status:'done',summary:'ok',[secret]:'echo'}),JSON.stringify({status:'done',summary:credential})];let responseText=texts[0]!;
 const server=createServer(async(req,res)=>{for await(const _ of req){}res.setHeader('Content-Type','application/json');res.end(JSON.stringify({stop_reason:'end_turn',content:[{type:'text',text:responseText}]}));});
 await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));const address=server.address();if(!address||typeof address==='string')throw Error('address');
 try{
  const model=new ConfiguredModelProvider({provider:'anthropic',model:'fixture',apiKeyEnv:'UNUSED',baseUrl:`http://127.0.0.1:${address.port}/v1`,maxOutputTokens:512},new WrightCorePolicy(),()=>credential);
  for(const raw of texts.slice(0,2)){responseText=raw;await assert.rejects(model.decide(input),(error:unknown)=>{assert.ok(error instanceof ModelOutputError);assert.equal((error.message+JSON.stringify(error.diagnostic)).includes(secret),false);assert.equal(error.cause,undefined);return true;});}
  responseText=texts[2]!;const decision=await model.decide(input);assert.equal(JSON.stringify(decision).includes(credential),false);
 }finally{server.closeAllConnections();await new Promise<void>(resolve=>server.close(()=>resolve()));}
});

await test('structured model roles accept one complete JSON envelope and keep declarative plan contracts authoritative',async()=>{
 let responseText='',lastInstructions='';
 const server=createServer(async(req,res)=>{
  let raw='';for await(const chunk of req)raw+=chunk;const body=JSON.parse(raw);
  lastInstructions=body.instructions??body.system??body.messages[0].content;
  const text=responseText;
  res.setHeader('Content-Type','application/json');res.end(JSON.stringify(req.url?.endsWith('/messages')?
   {stop_reason:'end_turn',content:[{type:'text',text}],usage:{input_tokens:20,output_tokens:10}}:req.url?.endsWith('/chat/completions')?
   {choices:[{finish_reason:'stop',message:{content:text}}],usage:{prompt_tokens:20,completion_tokens:10}}:
   {id:'response',object:'response',status:'completed',output:[{type:'message',id:'m',role:'assistant',status:'completed',content:[{type:'output_text',text,annotations:[]}]}],usage:{input_tokens:20,output_tokens:10}}));
 });
 await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));const address=server.address();if(!address||typeof address==='string')throw Error('address');
 const planRequest=TestRequestSchema.parse({id:'request',projectId:project.id,title:'Counter',goal:'Observe zero',createdAt:new Date().toISOString()});
 const plannedCase={id:'counter',title:'Counter',goal:'Observe zero',steps:[{id:'observe',title:'Observe',action:{type:'observe',screenshot:true,tree:true}}],checks:[{id:'zero',kind:'ui_locator',description:'Counter is zero',elementSelector:{resourceId:'counter'},locatorProperty:'text',expected:'0',timeoutMs:250}]};
 const goalPlan={subgoals:[{id:'observe',goal:'Observe counter',successCriteria:'Counter shows zero'}],unresolved:[]};
 const review={observationId:observation.id,verdict:'passed',reason:'Visible zero',evidence:'Counter shows zero'};
 const timeline={source:'fixture',mode:'snapshot' as const,startedAt:new Date().toISOString(),endedAt:new Date().toISOString(),startObservationId:observation.id,endObservationId:observation.id,frames:[0,1].map(sequence=>({sequence,receivedAt:new Date().toISOString(),mimeType:'image/png' as const,imageHash:observation.imageHash!,screenshot:png.toString('base64')}))};
 try{
  for(const provider of ['openai','openai-chat','anthropic']){
   const model=new ConfiguredModelProvider({provider,model:'fixture',apiKeyEnv:'UNUSED',baseUrl:`http://127.0.0.1:${address.port}/v1`,maxOutputTokens:1024},new WrightCorePolicy(),()=> 'synthetic-key');
   const search={status:'search_area',bounds:{x:.1,y:.2,width:.5,height:.2},reason:'One visible counter'},target={status:'found',bounds:{x:.2,y:.25,width:.2,height:.05},reason:'The counter button'},missing={status:'not_found',reason:'No visible matching target'},ambiguous={status:'ambiguous',reason:'Two visible matching targets'};
   const locating={project,instruction:'Locate the visible counter button',observation};
   const cases:Array<{value:unknown;invoke:()=>Promise<unknown>;expected:unknown}>=[
    {value:{cases:[plannedCase],unresolved:[]},invoke:()=>model.plan(project,planRequest),expected:[CaseSchema.parse(plannedCase)]},
    {value:{status:'done',summary:'Observed'},invoke:()=>model.decide(input),expected:{status:'done',summary:'Observed'}},
    {value:goalPlan,invoke:()=>model.planTask({...input}),expected:goalPlan},
    {value:review,invoke:()=>model.review({project,expectation:'Zero',observation}),expected:review},
    {value:{value:2},invoke:()=>model.query({project,instruction:'Read count',schema:{type:'integer'},observation}),expected:2},
    {value:{value:'stable'},invoke:()=>model.queryTimeline({project,instruction:'Read change',schema:{type:'string'},observation,timeline}),expected:'stable'},
    {value:search,invoke:()=>model.locate({...locating,stage:'search'}),expected:search},
    {value:target,invoke:()=>model.locate({...locating,stage:'precise'}),expected:target},
    {value:missing,invoke:()=>model.locate({...locating,stage:'search'}),expected:missing},
    {value:ambiguous,invoke:()=>model.locate({...locating,stage:'precise'}),expected:ambiguous},
   ];
   for(const fixture of cases){
    responseText=' \n```json\r\n'+JSON.stringify(fixture.value)+'\r\n```\n';
    assert.deepEqual(await fixture.invoke(),fixture.expected);
    if(fixture===cases[0]){
     const schema=JSON.parse(lastInstructions.split('Return one JSON object matching this domain schema: ').at(-1)!),item=schema.properties.cases.items;
     assert.equal(item.properties.mode.const,'plan');assert.equal(item.additionalProperties,false);
     for(const field of ['execution','source','codeHash'])assert.equal(Object.hasOwn(item.properties,field),false);
     assert.equal(item.properties.steps.minItems,1);assert.equal(item.properties.checks.minItems,1);
     assert.match(lastInstructions,/timeoutMs is allowed only on ui_locator or visual/);assert.match(lastInstructions,/Numeric text such as a counter must be a string/);
    }
    if(fixture.value===goalPlan){assert.match(lastInstructions,/explicitly supplied in the user goal as binding requirements/);assert.match(lastInstructions,/Use unresolved only for missing user inputs, authorization, access/);assert.match(lastInstructions,/Transient UI conditions.*not by themselves unresolved prerequisites/);}
    if([search,target,missing,ambiguous].includes(fixture.value as typeof search)){assert.match(lastInstructions,/without a value wrapper/);assert.equal(lastInstructions.includes('single value property'),false);}
   }
   // Locator stage identity and the general query envelope remain distinct.
   for(const incompatible of [target,{value:search}]){responseText=JSON.stringify(incompatible);await assert.rejects(model.locate({...locating,stage:'search'}),(error:unknown)=>error instanceof ModelOutputError&&error.diagnostic.kind==='schema');}
   responseText=JSON.stringify(search);await assert.rejects(model.query({project,instruction:'Read location',schema:{type:'object'},observation}),(error:unknown)=>error instanceof ModelOutputError&&error.diagnostic.kind==='contract');
   const blockedPlan={...goalPlan,unresolved:['The required test account is not supplied']};responseText=JSON.stringify(blockedPlan);assert.deepEqual(await model.planTask({...input}),blockedPlan);
   const decision=JSON.stringify({status:'done',summary:'Observed'}),fence='```json\n'+decision+'\n```';
   for(const malformed of ['Here is the answer\n'+fence,fence+'\nExplanation',fence+'\n'+fence,'```javascript\n'+decision+'\n```','```json\n'+decision]){
    responseText=malformed;await assert.rejects(model.decide(input),(error:unknown)=>error instanceof ModelOutputError&&error.diagnostic.kind==='syntax');
   }
   // A valid envelope never changes a rejected plan into an executable one.
   const invalidCases=[
    {...plannedCase,execution:{timeoutMs:1000}},
    {...plannedCase,source:{file:'invented.ts',line:1,column:1}},
    {...plannedCase,codeHash:'a'.repeat(64)},
    {...plannedCase,mode:'code'},
    {...plannedCase,steps:[]},
    {...plannedCase,steps:[plannedCase.steps[0],plannedCase.steps[0]]},
    {...plannedCase,checks:[{id:'zero',kind:'ui_text',description:'Counter is zero',expected:'0',timeoutMs:250}]},
    {...plannedCase,checks:[{...plannedCase.checks[0],expected:0}]},
   ];
   for(const invalid of invalidCases){responseText='```json\n'+JSON.stringify({cases:[invalid],unresolved:[]})+'\n```';await assert.rejects(model.plan(project,planRequest),(error:unknown)=>error instanceof ModelOutputError&&error.diagnostic.kind==='schema');}
  }
 }finally{server.closeAllConnections();await new Promise<void>(resolve=>server.close(()=>resolve()));}
});
