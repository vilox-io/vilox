import {readFile} from 'node:fs/promises';
import {Store,bytesHash,digest,id} from './store.js';
import {SuiteSchema,type Project,type Suite,type Scenario} from './contracts.js';
import {validateScenario} from './scenarios.js';
import {bindChecks} from './check-bindings.js';

/** A replay reuses these inputs, never the previous verdict or device state. */
export interface ExecutionPackage {
 id:string;version:1;createdAt:string;hash:string;projectId:string;sourceId:string;sourceHash:string;
 target:{appId:string;platform:string;allowedAppIds:string[];schemaHash?:string};
 suite:Suite;scenarios:Scenario[];captureNetwork:boolean;allowAccountActions:boolean;
 parentPackageId?:string;
}
async function target(project:Project){return{appId:project.appId,platform:project.platform,allowedAppIds:[...new Set(project.allowedAppIds??[])].sort(),...(project.schemaPath?{schemaHash:bytesHash(await readFile(project.schemaPath))}:{})};}
function content(pkg:ExecutionPackage){const {id:_,createdAt:__,hash:___,...value}=pkg;return value;}
function validateInputs(projectId:string,suite:Suite,scenarios:Scenario[],captureNetwork:boolean,schemaHash?:string){
 const frozenSuite=SuiteSchema.parse(suite);
 if(frozenSuite.projectId!==projectId)throw Error('执行包包含其他项目的数据');
 const caseIds=frozenSuite.cases.map(c=>c.id);
 if(new Set(caseIds).size!==caseIds.length)throw Error('执行包用例 ID 重复');
 if(new Set(scenarios.map(s=>s.id)).size!==scenarios.length)throw Error('执行包场景 ID 重复');
 for(const scene of scenarios){
  validateScenario(scene);
  if(scene.projectId!==projectId||!captureNetwork||!scene.caseIds.length||new Set(scene.caseIds).size!==scene.caseIds.length||scene.caseIds.some(key=>!caseIds.includes(key)))throw Error('执行包的 Mock 与用例或网络条件不匹配');
  if(scene.rules.some(rule=>rule.protocol==='grpc')&&!schemaHash)throw Error('gRPC Mock 执行包需要固定 PB 协议');
 }
 for(const c of frozenSuite.cases)if(c.design?.dataStrategy==='generated'&&!scenarios.some(s=>s.caseIds.includes(c.id)))throw Error('生成数据用例缺少冻结 Mock：'+c.title);
 for(const c of frozenSuite.cases){const bound=scenarios.filter(s=>s.caseIds.includes(c.id));for(const scene of bound.length?bound:[undefined])bindChecks(c.checks,scene);}
 return frozenSuite;
}
export async function freezeExecution(store:Store,project:Project,sourceId:string,suite:Suite,scenarios:Scenario[],captureNetwork:boolean,allowAccountActions:boolean,parentPackageId?:string){
 const frozenSuite=SuiteSchema.parse(suite),frozenScenarios=structuredClone(scenarios);
 const frozenTarget=await target(project);validateInputs(project.id,frozenSuite,frozenScenarios,captureNetwork,frozenTarget.schemaHash);
 const source=await store.get<any>('sources',sourceId);if(source.hash!==frozenSuite.sourceHash)throw Error('执行包与需求来源版本不一致');
 const value={version:1 as const,projectId:project.id,sourceId,sourceHash:digest(source),target:frozenTarget,suite:frozenSuite,scenarios:frozenScenarios,captureNetwork,allowAccountActions,...(parentPackageId?{parentPackageId}:{})};
 const pkg:ExecutionPackage={...value,id:id('execution'),createdAt:new Date().toISOString(),hash:digest(value)};
 await store.put('executions',pkg.id,pkg,true);return pkg;
}
export async function readExecution(store:Store,key:string){const pkg=await store.get<ExecutionPackage>('executions',key);if(pkg.version!==1||digest(content(pkg))!==pkg.hash)throw Error('冻结执行包校验失败');validateInputs(pkg.projectId,pkg.suite,pkg.scenarios,pkg.captureNetwork,pkg.target.schemaHash);return pkg;}
export async function verifyExecution(store:Store,key:string,project:Project){
 const pkg=await readExecution(store,key);
 if(pkg.projectId!==project.id||digest(pkg.target)!==digest(await target(project)))throw Error('App 身份、允许跳转范围或 PB 协议已改变，请重新准备测试数据');
 if(digest(await store.get('sources',pkg.sourceId))!==pkg.sourceHash)throw Error('原需求来源已变化，请重新设计测试');
 if(digest(await store.get('suites',pkg.suite.id))!==digest(pkg.suite))throw Error('冻结用例被修改，不能复用原执行包');
 for(const scene of pkg.scenarios)if(digest(await store.get('scenarios',scene.id))!==digest(scene))throw Error('冻结 Mock 被修改，不能复用原执行包');
 return pkg;
}
