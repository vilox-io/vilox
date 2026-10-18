import {
  RuntimeBindingInputSchema,
  RuntimeBindingSchema,
  verifyRuntimeBinding,
  verifyTestDefinition,
  digest,
  type RuntimeBinding,
  ProjectSchema,
  toProjectInput,
  freezeRunProject,
  ScenarioSchema,
  type Scenario,
  type TestPlan,
  type TestReport,
  FixtureCompiler,
  MockAdmissionResultSchema,
  verifyMockAdmission,
  MockAdmissionExecutionError
} from '@vilox/wright';
import {RunInputSchema} from '../../run-input.js';
import {id} from '../../store.js';
import {verifyFrozenNetworkSchema} from '../../network-schema.js';
import {admissionBinarySha256} from '../../network-admission.js';
import type {ServiceContext} from '../context.js';
import type {PreparedRun} from './types.js';
import type {MockAdmission} from './admission.js';

export class RunPreparation {
  constructor(
    private readonly context: Pick<ServiceContext, 'admissionOptions' | 'assertCurrentRuntime' | 'profiles' | 'runtimeId' | 'store'>,
    private readonly admission: Pick<MockAdmission, 'admitScenario'>
  ) {}

  async bindRuntime(input: unknown) {
    await this.context.assertCurrentRuntime();
    const value = RuntimeBindingInputSchema.parse(input),
      plan = await this.context.store.get<TestPlan>('test-plans', value.planId);
    if (!plan.projectSnapshot) throw new Error('A RuntimeBinding requires a frozen TestDefinition');
    const project = freezeRunProject(
      ProjectSchema.parse({
        ...plan.projectSnapshot,
        ...(value.networkRoute === undefined ? {} : {networkRoute: value.networkRoute ?? undefined}),
        deviceId: value.deviceId,
        updatedAt: new Date().toISOString()
      })
    );
    this.context.profiles.profileFor(project.profileId).validateProject(project);
    if (project.schemaPath)
      await verifyFrozenNetworkSchema(this.context.store, project.schemaPath, project.schemaSnapshot!.hash);
    const content = {
      id: id('binding'),
      planId: plan.id,
      definitionHash: verifyTestDefinition(plan),
      runtimeId: this.context.runtimeId,
      deviceId: value.deviceId,
      projectSnapshot: toProjectInput(project),
      ...(value.environment ? {environment: value.environment} : {}),
      createdAt: new Date().toISOString()
    };
    const binding = RuntimeBindingSchema.parse({...content, hash: digest(content)});
    await this.context.store.put('runtime-bindings', binding.id, binding, true);
    return binding;
  }

  async prepareRun(input: unknown, requireBaseline = false): Promise<PreparedRun> {
    const value = RunInputSchema.parse(input);
    if (requireBaseline && !value.baselineReportId)
      throw new Error('Regression execution requires baselineReportId');
    const plan = await this.context.store.get<TestPlan>('test-plans', value.planId);
    if (!plan.projectSnapshot)
      throw new Error('Plan has no frozen project configuration; create a new plan before execution');
    const binding = value.runtimeBindingId
      ? verifyRuntimeBinding(
          await this.context.store.get<RuntimeBinding>('runtime-bindings', value.runtimeBindingId),
          plan,
          this.context.runtimeId
        )
      : await this.bindRuntime({planId: plan.id, deviceId: value.deviceId, environment: value.environment});
    if (
      binding.deviceId !== value.deviceId ||
      (value.environment && digest(value.environment) !== digest(binding.environment))
    )
      throw new Error('Run input differs from its immutable RuntimeBinding');
    value.environment = binding.environment;
    const project = freezeRunProject(
      ProjectSchema.parse({...binding.projectSnapshot, updatedAt: binding.createdAt})
    );
    const scenario = value.scenarioId
      ? ScenarioSchema.parse(await this.context.store.get<Scenario>('scenarios', value.scenarioId))
      : undefined;
    const baseline = value.baselineReportId
      ? await this.context.store.get<TestReport>('test-reports', value.baselineReportId)
      : undefined;
    if (baseline && (baseline.projectId !== project.id || baseline.planId !== plan.id))
      throw new Error('Baseline report belongs to another project or plan');
    return {value, plan, project, scenario, baseline, binding};
  }

  async admitPreparedRun(item: PreparedRun, signal?: AbortSignal) {
    signal?.throwIfAborted();
    const {value, plan, project, scenario} = item,
      caseIds = value.caseIds ?? plan.cases.map((testCase) => testCase.id);
    new FixtureCompiler(this.context.profiles.profileFor(project.profileId)).compile(
      project,
      plan,
      caseIds,
      scenario
    );
    if (!scenario) {
      if (value.mockAdmissionId || item.admission)
        throw new MockAdmissionExecutionError('unexpected_admission');
      return;
    }
    if (value.captureNetwork === false) throw new Error('Fixture scenarios require network capture');
    const result =
      item.admission ??
      (value.mockAdmissionId
        ? MockAdmissionResultSchema.parse(
            await this.context.store.get('mock-admissions', value.mockAdmissionId)
          )
        : await this.admission.admitScenario({planId: plan.id, scenarioId: scenario.id, caseIds}, signal));
    const verified = verifyMockAdmission(result, {
      plan,
      project,
      scenario,
      caseIds,
      runtimeId: this.context.runtimeId
    });
    // A saved receipt cannot authorize another installed binary or a changed graph.
    await this.context.assertCurrentRuntime();
    if (verified.nativeBinarySha256 !== (await admissionBinarySha256(this.context.admissionOptions.binary)))
      throw new MockAdmissionExecutionError(
        'binary_binding_mismatch',
        {id: verified.id, hash: verified.hash},
        verified.status
      );
    if (project.schemaPath)
      await verifyFrozenNetworkSchema(this.context.store, project.schemaPath, project.schemaSnapshot!.hash);
    signal?.throwIfAborted();
    item.admission = verified;
    return verified;
  }
}
