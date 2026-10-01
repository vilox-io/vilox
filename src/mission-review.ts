import {Store} from './store.js';
import {aggregate,type RunRecord,type Suite,type Scenario} from './contracts.js';
import {readExecution} from './execution-package.js';
import type {Mission} from './missions.js';
import type {MissionReview,ReviewItem,ReviewAttempt,ItemState} from './mission-review-contract.js';
export type {MissionReview,ReviewItem} from './mission-review-contract.js';

async function optional<T>(store:Store,folder:string,key:string):Promise<T|undefined>{try{return await store.get<T>(folder,key)}catch(e:any){if(e.code==='ENOENT')return undefined;throw e}}
const runState=(run:RunRecord):ItemState=>run.status==='running'?'running':run.verdict==='failed'?'failed':run.status==='blocked'||run.status==='cancelled'?'blocked':'inconclusive';
const resultState=(run:RunRecord,result:RunRecord['results'][number],checks:ReviewAttempt['checks']=result.checks):ItemState=>run.status==='running'?'running':aggregate([{verdict:result.verdict},...result.checks.map(check=>({verdict:check.verdict})),...checks.map(check=>({verdict:check.verdict})),...(run.verdict==='passed'?[]:[{verdict:run.verdict==='failed'?'inconclusive' as const:run.verdict}]),...(result.status!=='completed'||run.status!=='completed'?[{verdict:'blocked' as const}]:[])]);
const unresolvedResultState=(run:RunRecord,result:RunRecord['results'][number]):ItemState=>run.status==='running'?'running':result.verdict==='failed'||result.checks.some(check=>check.verdict==='failed')||run.verdict==='failed'?'failed':result.status!=='completed'||run.status==='blocked'||run.status==='cancelled'?'blocked':'inconclusive';
const checkVerdict=(checks:ReviewAttempt['checks'],id:string)=>{const recorded=checks.filter(x=>x.checkId===id);return recorded.length?aggregate(recorded):'inconclusive' as const};
export async function missionReview(store:Store,key:string):Promise<MissionReview>{
 const mission=await store.get<Mission>('missions',key),gaps=[...(mission.gaps??[])];
 const addGap=(value:string)=>{if(!gaps.includes(value))gaps.push(value)};
 let frozen:Awaited<ReturnType<typeof readExecution>>|undefined,frozenError:string|undefined;
 if(mission.executionPackageId){
  try{frozen=await readExecution(store,mission.executionPackageId)}catch(e:any){frozenError=e.message;addGap(`冻结执行包 ${mission.executionPackageId} 缺失或不可读取：${e.message}`)}
  if(frozen){
   const mismatch=frozen.projectId!==mission.projectId?'项目':frozen.sourceId!==mission.sourceId?'来源':mission.executionSuiteId!==undefined&&frozen.suite.id!==mission.executionSuiteId?'执行用例':'';
   if(mismatch){frozenError=`冻结执行包与任务${mismatch}身份不匹配`;addGap(frozenError);frozen=undefined;}
  }
 }
 const storedSuite=mission.suiteId?await optional<Suite>(store,'suites',mission.suiteId):undefined;
 if(mission.suiteId&&!storedSuite)addGap(`测试设计 ${mission.suiteId} 缺失`);
 const savedExecution=mission.executionSuiteId?await optional<Suite>(store,'suites',mission.executionSuiteId):undefined;
 if(mission.executionSuiteId&&!savedExecution&&!frozen)addGap(`可执行用例 ${mission.executionSuiteId} 缺失`);
 const suite=frozen?{...(storedSuite??frozen.suite),cases:[...(storedSuite?.cases??[]).map(c=>frozen!.suite.cases.find(saved=>saved.id===c.id)??c),...frozen.suite.cases.filter(saved=>!(storedSuite?.cases??[]).some(c=>c.id===saved.id))]}:storedSuite;
 const execution=frozen?.suite??savedExecution;
 const scenarioIds=[...new Set(mission.scenarioIds??[])];
 const storedScenes=(await Promise.all(scenarioIds.map(id=>optional<Scenario>(store,'scenarios',id))));
 for(let i=0;i<scenarioIds.length;i++)if(!storedScenes[i])addGap(`数据场景 ${scenarioIds[i]} 缺失`);
 const scenes=frozen?.scenarios??storedScenes.filter((scene):scene is Scenario=>!!scene);
 const scenesById=new Map(scenes.map(scene=>[scene.id,scene]));
 const activeTask=mission.activeTaskId?await optional<any>(store,'tasks',mission.activeTaskId):undefined;
 if(mission.activeTaskId&&!activeTask)addGap(`活动任务 ${mission.activeTaskId} 缺失`);
 const live=activeTask?.ownedRunIds??[];
 const runIds=[...new Set([...(mission.runIds??[]),...(mission.discoveryRunIds??[]),...live])];
 const loadedRuns=await Promise.all(runIds.map(id=>optional<RunRecord>(store,'runs',id)));
 for(let i=0;i<runIds.length;i++)if(!loadedRuns[i])addGap(`运行记录 ${runIds[i]} 缺失`);
 const runs=loadedRuns.filter((run):run is RunRecord=>!!run);
 const expectedSuiteId=execution?.id??mission.executionSuiteId;
 for(const runId of runIds.filter(id=>!(mission.discoveryRunIds??[]).includes(id))){const run=runs.find(r=>r.id===runId);if(run&&(run.projectId!==mission.projectId||run.suiteId!==expectedSuiteId))addGap(`运行 ${run.id} 与本任务的项目或执行用例不匹配`);}
 const caseRuns=runs.filter(r=>r.projectId===mission.projectId&&r.suiteId===expectedSuiteId);
 const runContracts=new Map<string,any>();
 const readRunContract=async(run:RunRecord)=>{if(runContracts.has(run.id))return runContracts.get(run.id);const contract=await optional<any>(store,`runs/${run.id}`,'contract');runContracts.set(run.id,contract);return contract;};
 const isCaptureOnly=(contract:any,caseId:string,scenarioId:string|undefined,bound:Scenario[],generated:boolean)=>Boolean(scenarioId&&!bound.length&&!generated&&contract?.project?.id===mission.projectId&&contract?.case?.id===caseId&&contract?.scenario?.projectId===mission.projectId&&contract?.scenario?.id===scenarioId&&Array.isArray(contract.scenario.rules)&&contract.scenario.rules.length===0);
 const legacy=mission.status==='completed'&&!!mission.analysisId&&!!mission.executionSuiteId&&!!suite&&!!execution&&!mission.executionPackageId&&!mission.autoData&&!mission.captureNetwork&&!mission.allowAccountActions&&!scenes.length;
 const available=!['running','waiting_device'].includes(mission.status)&&!!mission.executionSuiteId&&!!execution&&(!!frozen||legacy);
 const replay={available,selectable:available&&!!frozen,requiresAccountConfirmation:mission.allowAccountActions,reason:available?undefined:frozenError??(['running','waiting_device'].includes(mission.status)?'当前任务尚未结束':!mission.executionSuiteId?'尚无冻结执行用例':mission.executionPackageId?'冻结执行包不可用，不能复测':'历史任务未保存执行包，请按原目标重新准备一次')};
 const items:ReviewItem[]=[],unresolved:{caseId:string;run:RunRecord;resultIndex:number|null;checks:ReviewAttempt['checks'];error?:string;reason:string;state:ItemState}[]=[];
 const noResultContracts=new Map<string,any>();
 for(const run of caseRuns)for(const [index,result] of run.results.entries()){
  const testCase=suite?.cases.find(c=>c.id===result.caseId);if(!testCase){addGap(`运行 ${run.id} 的结果引用了冻结用例之外的 ${result.caseId}`);continue;}
  const bound=scenes.filter(scene=>scene.caseIds.includes(testCase.id));
  const scene=result.scenarioId?scenesById.get(result.scenarioId):undefined;
  const generated=testCase.design?.dataStrategy==='generated';
  if(scene&&bound.some(item=>item.id===scene.id))continue;
  let contract:any;
  if(result.scenarioId){contract=await readRunContract(run);if(isCaptureOnly(contract,testCase.id,result.scenarioId,bound,generated))continue;}
  else if(!bound.length&&!generated){contract=await readRunContract(run);if(!contract?.scenario)continue;}
  const reason=result.scenarioId?`运行引用的数据场景 ${result.scenarioId} 无法归属到冻结范围`:contract?.scenario?'运行未记录冻结合同中的数据场景身份':'运行未记录数据场景，不能将变体结果计为真实环境用例通过';
  addGap(`运行 ${run.id} 用例 ${testCase.id}：${reason}`);
  unresolved.push({caseId:testCase.id,run,resultIndex:index,checks:result.checks,error:result.error??run.error,reason,state:unresolvedResultState(run,result)});
 }
 for(const run of caseRuns.filter(r=>!r.results.length)){
  const contract=await readRunContract(run);
  if(contract)noResultContracts.set(run.id,contract);else addGap(`运行 ${run.id} 缺少冻结执行合同`);
  const caseId=run.caseId??contract?.case?.id;
  const scenarioId=contract?.scenario?.id as string|undefined;
  if(!caseId||!suite?.cases.some(c=>c.id===caseId)){
   addGap(`运行 ${run.id} 无法归属到冻结用例`);continue;
  }
  const testCase=suite.cases.find(c=>c.id===caseId)!;
  const bound=scenes.filter(scene=>scene.caseIds.includes(caseId));
  const selectedScene=scenarioId?scenesById.get(scenarioId):undefined;
  const generated=testCase.design?.dataStrategy==='generated';
  if(selectedScene&&selectedScene.caseIds.includes(caseId))continue;
  if(!scenarioId&&!contract?.scenario&&!bound.length&&!generated)continue;
  if(isCaptureOnly(contract,caseId,scenarioId,bound,generated))continue;
  const reason=!scenarioId?(contract?.scenario?'运行合同中的数据场景身份缺失':'运行未记录数据场景，无法归属到具体变体'):selectedScene?'运行的数据场景未绑定到该用例':`运行引用的数据场景 ${scenarioId} 缺失或不属于冻结范围`;
  addGap(`运行 ${run.id}：${reason}`);
  unresolved.push({caseId,run,resultIndex:null,checks:[],error:run.error,reason,state:runState(run)});
 }
 for(const c of suite?.cases??[]){
  const bound=scenes.filter(s=>s.caseIds.includes(c.id));
  for(const scene of bound.length?bound:[undefined]){
   const attempts:ReviewAttempt[]=[];
   for(const run of caseRuns){
    for(const [index,result] of run.results.entries()){
     if(result.caseId!==c.id)continue;
     if(scene){if(result.scenarioId!==scene.id)continue;}
     else{
      if(bound.length||c.design?.dataStrategy==='generated')continue;
      if(result.scenarioId){const contract=await readRunContract(run);if(!isCaptureOnly(contract,c.id,result.scenarioId,bound,false))continue;}
      else if((await readRunContract(run))?.scenario)continue;
     }
     const checks=c.checks.map(check=>({checkId:check.id,verdict:checkVerdict(result.checks,check.id)} as any));
     const state=resultState(run,result,checks);
     attempts.push({runId:run.id,resultIndex:index,at:run.startedAt,state,checks:result.checks,error:result.error??run.error});
    }
    if(!run.results.length){
     const contract=noResultContracts.get(run.id),contractCaseId=run.caseId??contract?.case?.id;
     if(contractCaseId!==c.id)continue;
     const contractSceneId=contract?.scenario?.id as string|undefined;
     if(scene){if(contractSceneId!==scene.id)continue;}
     else{
      if(bound.length||c.design?.dataStrategy==='generated')continue;
      if(contract?.scenario&&!isCaptureOnly(contract,c.id,contractSceneId,bound,false))continue;
     }
     attempts.push({runId:run.id,resultIndex:null,at:run.startedAt,state:runState(run),checks:[],error:run.error});
    }
   }
   attempts.sort((a,b)=>a.at.localeCompare(b.at)||a.runId.localeCompare(b.runId));
   const inExecution=!!execution?.cases.some(x=>x.id===c.id);
   const designOnly=mission.fullSourcePlan===true&&mission.status==='planned'&&!mission.executionSuiteId;
   const blocked=(!designOnly&&!inExecution)||c.unresolved.length>0||c.preconditions.length>0||c.design?.basis==='hypothesis'||!designOnly&&c.design?.dataStrategy==='generated'&&!scene;
   const state:ItemState=attempts.some(a=>a.state==='failed')?'failed':attempts.some(a=>a.state==='running')?'running':attempts.length?aggregate(attempts.map(a=>({verdict:a.state as 'passed'|'failed'|'blocked'|'inconclusive'}))):blocked?'blocked':'not_run';
   items.push({id:c.id+'::'+(scene?.id??'live'),caseId:c.id,title:c.title,testCase:c,scenario:scene?{id:scene.id,name:scene.name,hash:scene.hash}:undefined,state,reason:blocked?[...c.unresolved,...c.preconditions,c.design?.basis==='hypothesis'?'预期尚未确认':'',!designOnly&&c.design?.dataStrategy==='generated'&&!scene?'尚无适配的独立数据场景':'',!designOnly&&!inExecution?'未进入本轮可执行范围':''].filter(Boolean).join('；'):undefined,attempts,replayable:replay.selectable&&inExecution});
  }
 }
 for(const entry of unresolved){
  const testCase=suite?.cases.find(c=>c.id===entry.caseId);if(!testCase)continue;
  items.push({id:`${entry.caseId}::unresolved::${entry.run.id}::${entry.resultIndex??'run'}`,caseId:entry.caseId,title:`${testCase.title} · 数据场景无法归属`,testCase,state:entry.state,reason:entry.reason,attempts:[{runId:entry.run.id,resultIndex:entry.resultIndex,at:entry.run.startedAt,state:entry.state,checks:entry.checks,error:entry.error}],replayable:false});
 }
 const rank:Record<ItemState,number>={failed:0,running:1,blocked:2,inconclusive:3,not_run:4,passed:5};items.sort((a,b)=>rank[a.state]-rank[b.state]||a.title.localeCompare(b.title));
 const counts:Record<ItemState,number>={passed:0,failed:0,blocked:0,inconclusive:0,running:0,not_run:0};for(const item of items)counts[item.state]++;
 for(const sceneId of scenarioIds)if(!scenesById.has(sceneId)&&!gaps.some(g=>g.includes(sceneId)))addGap(`数据场景 ${sceneId} 不在可读取的冻结范围内`);
 const relatives=(await store.list<Mission>('missions')).filter(m=>m.projectId===mission.projectId&&(m.id===mission.parentMissionId||m.parentMissionId===mission.id)).map(m=>({id:m.id,createdAt:m.createdAt,status:m.status,verdict:m.verdict,parentMissionId:m.parentMissionId}));
 const analysis=mission.analysisId?await optional<MissionReview['analysis']>(store,'analyses',mission.analysisId):undefined;
 if(mission.analysisId&&!analysis)addGap(`需求分析 ${mission.analysisId} 缺失`);
 return{mission,analysis,requirementCoverage:suite?.requirementCoverage,items,counts,gaps:[...new Set([...gaps,...(suite?.coverage?.filter(c=>c.disposition==='deferred').map(c=>c.sourceId+'：'+c.reason)??[])])],explorationRuns:runs.filter(r=>(mission.discoveryRunIds??[]).includes(r.id)&&r.projectId===mission.projectId).map(r=>({id:r.id,at:r.startedAt,verdict:r.verdict})),replay,related:relatives};
}
