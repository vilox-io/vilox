import {testDefinitionHash} from './runtime-binding.js';
import {CaseSchema,TestPlanSchema,toProjectInput,freezeRunProject,type Project,type TestPlan,type TestRequest,type TestCase,type Scenario,type SourceDocument} from './contracts.js';
import type {PlanningModel} from './model.js';
import type {TestProfile} from './profile.js';
import {validateScenario} from './scenarios.js';
import {digest,id} from './identity.js';

/** Serial groups are atomic scheduling units; their frozen declaration order is authoritative. */
export function orderTestCases(selected:readonly TestCase[],complete:readonly TestCase[]=selected){
 const selectedIds=new Set(selected.map(c=>c.id)),units=new Map<string,TestCase[]>(),completed=new Set<string>(),ordered:TestCase[]=[];
 for(const c of selected){for(const dep of c.dependsOn){if(dep===c.id)throw new Error(`Case ${c.id} cannot depend on itself`);if(!selectedIds.has(dep))throw new Error(`Case ${c.id} requires selected dependency ${dep}`);}const key=c.execution?.serialGroup?'serial:'+c.execution.serialGroup:'case:'+c.id;const members=units.get(key)??[];members.push(c);units.set(key,members);}
 for(const [key,members] of units)if(key.startsWith('serial:')){
  const declaration=complete.filter(c=>c.execution?.serialGroup===members[0]!.execution!.serialGroup);if(declaration.length!==members.length)throw new Error('A serial group must be selected as a complete unit');
  const positions=new Map(declaration.map((c,i)=>[c.id,i]));members.sort((a,b)=>positions.get(a.id)!-positions.get(b.id)!);
  for(const [index,c] of members.entries())for(const dep of c.dependsOn)if(positions.has(dep)&&positions.get(dep)!>=index)throw new Error('Serial dependencies must follow frozen declaration order');
 }
 const pending=new Map([...units].map(([key,members])=>{const ids=new Set(members.map(c=>c.id));return[key,{members,dependencies:members.flatMap(c=>c.dependsOn).filter(dep=>!ids.has(dep))}] as const;}));
 while(pending.size){const ready=[...pending].filter(([,unit])=>unit.dependencies.every(dep=>completed.has(dep)));if(!ready.length)throw new Error('Selected case dependencies cannot be scheduled as atomic units');for(const [key,unit] of ready){ordered.push(...unit.members);for(const c of unit.members)completed.add(c.id);pending.delete(key);}}
 return ordered;
}
export class FixtureCompiler {
  constructor(private readonly profile: TestProfile) {}
  compile(project: Project, plan: TestPlan, caseIds: string[], scenario?: Scenario) {
    this.profile.validateProject(project);
    const selected = caseIds.map(caseId => {
      const testCase = plan.cases.find(candidate => candidate.id === caseId);
      if (!testCase) throw new Error(`Plan does not contain case ${caseId}`);
      this.profile.validateCase(testCase);
      return testCase;
    });
    if (new Set(caseIds).size !== caseIds.length) throw new Error('RunSpec contains duplicate case IDs');
    const ordered=orderTestCases(selected,plan.cases);
    if (!scenario) {
      if (selected.some(testCase => testCase.checks.some(check => check.requiresMock || check.ruleRef === 'scenario'))) throw new Error('Selected cases require a frozen fixture scenario');
      return ordered.map(testCase => CaseSchema.parse({...testCase, checks: this.profile.bindChecks(testCase.checks, undefined)}));
    }
    validateScenario(scenario);
    this.profile.validateScenario(scenario);
    if (scenario.projectId !== project.id) throw new Error('Scenario belongs to another project');
    if (!scenario.caseIds.length) throw new Error('Scenario must explicitly bind its test cases');
    for (const testCase of ordered) if (!scenario.caseIds.includes(testCase.id)) throw new Error(`Scenario is not bound to case ${testCase.id}`);
    return ordered.map(testCase => CaseSchema.parse({...testCase, checks: this.profile.bindChecks(testCase.checks, scenario)}));
  }
}

export class TestPlanner {
  constructor(private readonly profile: TestProfile, private readonly provider?: PlanningModel) {}

  async plan(project: Project, request: TestRequest, sources: SourceDocument[] = [], signal?: AbortSignal): Promise<TestPlan> {
    project=freezeRunProject(project);
    if (request.projectId !== project.id) throw new Error('Request belongs to another project');
    this.profile.validateProject(project);
    const cases = request.cases?.map(testCase => CaseSchema.parse(testCase))
      ?? await this.provider?.plan(project, request, sources, signal)
      ?? (() => { throw new Error('A prose request needs an explicitly configured ModelProvider'); })();
    if (!cases.length) throw new Error('Test plan contains no cases');
    const allowedSources = new Set(request.sourceIds);
    for (const testCase of cases) {
      this.profile.validateCase(testCase);
      if (testCase.platform && testCase.platform !== project.platform) throw new Error(`Case ${testCase.id} targets ${testCase.platform}, not project platform ${project.platform}`);
      if (testCase.sourceIds.some(sourceId => !allowedSources.has(sourceId)) || testCase.checks.some(check => check.sourceIds.some(sourceId => !allowedSources.has(sourceId)))) throw new Error(`Case ${testCase.id} references a source outside this request`);
      if (testCase.preconditions.length || testCase.unresolved.length) {
        // The plan remains useful and reviewable, but RunCoordinator will not
        // silently execute a case with unresolved prerequisites.
      }
    }
    const plan=TestPlanSchema.parse({
      id: id('plan'),
      requestId: request.id,
      projectSnapshot:toProjectInput(project),
      projectId: project.id,
      project: {appId: project.appId, platform: project.platform, profileId: project.profileId},
      title: request.title,
      cases,
      sourceHash: digest({title: request.title, goal: request.goal, constraints: request.constraints, sources: sources.map(source => ({name: source.name, hash: source.hash})), cases}),
      createdAt: new Date().toISOString(),
    });
    return TestPlanSchema.parse({...plan,definition:{hash:testDefinitionHash(plan,request.purpose,request.requirements),purpose:request.purpose,requirements:request.requirements}});
  }
}
