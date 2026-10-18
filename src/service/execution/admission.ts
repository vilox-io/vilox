import {
  verifyTestDefinition,
  ProjectSchema,
  freezeRunProject,
  ScenarioSchema,
  type Scenario,
  type TestPlan,
  FixtureCompiler,
  MockAdmissionInputSchema
} from '@vilox/wright';
import {id} from '../../store.js';
import {admitNativeMock} from '../../network-admission.js';
import type {ServiceContext} from '../context.js';

export class MockAdmission {
  constructor(
    private readonly context: Pick<
      ServiceContext,
      | 'activeOperations'
      | 'admissionCleanup'
      | 'admissionOptions'
      | 'assertCurrentRuntime'
      | 'profiles'
      | 'runtimeId'
      | 'store'
    >
  ) {}

  async admitScenario(input: unknown, parentSignal?: AbortSignal) {
    await this.context.assertCurrentRuntime();
    const value = MockAdmissionInputSchema.parse(input);
    const plan = await this.context.store.get<TestPlan>('test-plans', value.planId);
    verifyTestDefinition(plan);
    if (!plan.projectSnapshot) throw new Error('Admission requires a frozen TestDefinition');
    const project = freezeRunProject(
      ProjectSchema.parse({...plan.projectSnapshot, updatedAt: plan.createdAt})
    );
    const scenario = ScenarioSchema.parse(
      await this.context.store.get<Scenario>('scenarios', value.scenarioId)
    );
    const caseIds = value.caseIds ?? plan.cases.map((testCase) => testCase.id);
    new FixtureCompiler(this.context.profiles.profileFor(project.profileId)).compile(
      project,
      plan,
      caseIds,
      scenario
    );
    const operationId = id('admission'),
      controller = new AbortController(),
      signal = parentSignal ? AbortSignal.any([parentSignal, controller.signal]) : controller.signal;
    this.context.activeOperations.set(operationId, {
      kind: 'admission',
      controller,
      startedAt: new Date().toISOString(),
      label: 'Offline Mock admission'
    });
    try {
      return await admitNativeMock(
        this.context.store,
        {
          plan,
          scenario,
          caseIds,
          runtimeId: this.context.runtimeId,
          timeoutMs: value.timeoutMs,
          operationId
        },
        {
          ...this.context.admissionOptions,
          retain: (id, cleanup) => this.context.admissionCleanup.set(id, cleanup),
          release: (id) => this.context.admissionCleanup.delete(id)
        },
        signal
      );
    } finally {
      this.context.activeOperations.delete(operationId);
    }
  }
}
