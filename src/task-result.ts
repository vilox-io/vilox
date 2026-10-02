import {aggregate,type Device,type RunRecord,type Scenario,type Suite,type Verdict} from './contracts.js';
import {Store,digest} from './store.js';
import {taskBuildSelection,assertRunBuild,type BuildSelection} from './app-build-binding.js';

/** Validate execution evidence before accepting an executor's completion message. */
export async function completedTaskVerdict(store:Store,task:BuildSelection&{id?:string;projectId:string;target:{appId:string;platform:string};device:Device;ownedRunIds?:string[];captureNetwork?:boolean},suite:Suite,scenes:Scenario[],runs:RunRecord[]):Promise<Verdict>{
 if(!task.id&&(task.buildId||task.buildBinding))throw Error('Selected App build task has no immutable owner identity');
 const selected=task.id?await taskBuildSelection(store,task):{};
 const verdicts:{verdict:Verdict}[]=[];
 for(const run of runs){
  if(!task.ownedRunIds?.includes(run.id))throw Error('结果运行不属于当前任务');
  if(run.projectId!==task.projectId||run.suiteId!==suite.id||run.device.id!==task.device.id||run.device.platform!==task.device.platform||run.status==='running')throw Error('运行没有完成或设备/用例不匹配');
  verdicts.push(run);
  if(run.status!=='completed'||run.cleanup?.status==='failed')verdicts.push({verdict:'blocked'});
  // Legacy unselected failed setup may have no contract. Bound setup must
  // retain its immutable rejected admission, and can never supply coverage.
  let contract:any;
  try{contract=await store.get(`runs/${run.id}`,'contract');}catch(error:any){
   if(error.code!=='ENOENT'||run.results.length||selected.buildBinding)throw Error(`运行 ${run.id} 缺少冻结执行合同`);
  }
  await assertRunBuild(store,selected,run,contract??{},!run.results.length);
  if(contract&&(!run.contractHash||digest(contract)!==run.contractHash||contract.project?.id!==task.projectId||contract.project.appId!==task.target.appId||contract.project.platform!==task.target.platform))throw Error(`运行 ${run.id} 冻结执行合同校验失败`);
  if(!run.results.length){verdicts.push({verdict:'blocked'});continue;}
  for(const result of run.results){
   const testCase=suite.cases.find(c=>c.id===result.caseId);
   if(!testCase||run.caseId!==result.caseId||!contract.case||!Array.isArray(contract.checks)||digest(contract.case)!==digest(testCase)||digest(contract.checks)!==digest(testCase.checks))throw Error(`运行 ${run.id} 与冻结用例或检查不匹配`);
   const bound=scenes.filter(scene=>scene.caseIds.includes(testCase.id));
   const scene=bound.find(scene=>scene.id===result.scenarioId);
   if(scene){
    if(!contract.scenario||digest(contract.scenario)!==digest(scene))throw Error(`运行 ${run.id} 与冻结 Mock 场景不匹配`);
   }else{
    if(bound.length||testCase.design?.dataStrategy==='generated')throw Error(`运行 ${run.id} 缺少用例绑定的 Mock 场景`);
    // Live capture owns an empty scene solely for collecting traffic.
    const captureOnly=task.captureNetwork===true&&result.scenarioId&&contract.scenario?.id===result.scenarioId&&contract.scenario.projectId===task.projectId&&Array.isArray(contract.scenario.rules)&&contract.scenario.rules.length===0;
    if(!(result.scenarioId===null&&!contract.scenario)&&!captureOnly)throw Error(`运行 ${run.id} 的数据场景不属于冻结范围`);
   }
   // HostSessions adds mandatory hit checks for required rules; these also belong to the frozen input.
   const expected=[...testCase.checks.map(check=>check.id),...(scene?.rules??[]).filter(rule=>rule.required).map(rule=>'required_'+rule.id)];
   if(result.checks.some(check=>!expected.includes(check.checkId))||result.status==='completed'&&expected.some(id=>!result.checks.some(check=>check.checkId===id)))throw Error(`运行 ${run.id} 的检查结果未覆盖冻结检查点或包含未知检查`);
   verdicts.push(result,...result.checks);
   if(result.status!=='completed')verdicts.push({verdict:'blocked'});
  }
 }
 return aggregate(verdicts);
}
