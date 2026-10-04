import type {Observation} from '@vela/device/protocol';
import type {Check, CheckResult, NetworkFlow, NetworkObservation, Project, Scenario, TestCase} from './contracts.js';

const genericModes = new Set(['', 'replace', 'overlay', 'pb_patch', 'json_patch']);
const genericPatches = new Set(['assert_unset', 'add', 'replace', 'remove', 'test']);

export function validateProfileScenario(scenario: Scenario, extension: {modes?: readonly string[]; patches?: readonly string[]} = {}) {
  const modes = new Set([...genericModes, ...(extension.modes ?? [])]);
  const patches = new Set([...genericPatches, ...(extension.patches ?? [])]);
  for (const rule of scenario.rules) {
    if (!modes.has(rule.mode ?? '')) throw new Error(`Profile does not support rule mode ${rule.mode}`);
    if (rule.marker && !(extension.modes ?? []).includes(rule.mode ?? '')) throw new Error('Test markers belong to an explicit profile rule mode');
    for (const patch of rule.patches) if (!patches.has(patch.op)) throw new Error(`Profile does not support patch operation ${patch.op}`);
  }
}

export interface TestProfile {
  readonly id: string;
  readonly name: string;
  planningInstructions(project: Project): readonly string[];
  validateProject(project: Project): void;
  validateCase(testCase: TestCase): void;
  validateScenario(scenario: Scenario): void;
  bindChecks(checks: readonly Check[], scenario: Scenario | undefined): Check[];
  needsNetwork(check: Check): boolean;
  evaluate(check: Check, observation: Observation | undefined, network: NetworkObservation | undefined): CheckResult | undefined;
  summarizeNetwork(flows: readonly NetworkFlow[]): Record<string, unknown>;
}

export class GenericTestProfile implements TestProfile {
  readonly id = 'generic';
  readonly name = 'Generic mobile application';
  planningInstructions() {
    return [
      'Design executable mobile tests from the supplied requirements.',
      'Use semantic selectors and explicit expected results. Do not infer acceptance from the current implementation.',
    ];
  }
  validateProject(project: Project) {
    if (project.profileId !== this.id) throw new Error(`Profile ${this.id} cannot execute project profile ${project.profileId}`);
  }
  validateCase(testCase: TestCase) {
    if (testCase.profileData !== undefined || testCase.checks.some(check => check.kind === 'profile')) throw new Error('Generic tests cannot contain product-profile data or checks');
  }
  validateScenario(scenario: Scenario) { validateProfileScenario(scenario); }
  bindChecks(checks: readonly Check[]) { return checks.map(check => structuredClone(check)); }
  needsNetwork(check: Check) { return ['network_count', 'network_field', 'event_count', 'mock_hit'].includes(check.kind); }
  evaluate() { return undefined; }
  summarizeNetwork() { return {}; }
}
