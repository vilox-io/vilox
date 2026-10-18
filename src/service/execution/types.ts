import type {
  RuntimeBinding,
  Project,
  Scenario,
  TestPlan,
  TestReport,
  CodeExecutor,
  BatchEnvironmentScope,
  BatchPreparationScope,
  AgentTrace,
  MockAdmissionResult
} from '@vilox/wright';
import type {RunInputSchema} from '../../run-input.js';
import type {BatchNetworkRuntime} from '../../batch-network.js';
import type {z} from 'zod';
import type {DeviceReservation, DeviceSession} from '@vilox/device/integration';

export interface PreparedRun {
  binding: RuntimeBinding;
  value: z.output<typeof RunInputSchema>;
  plan: TestPlan;
  project: Project;
  scenario?: Scenario;
  baseline?: TestReport;
  admission?: MockAdmissionResult;
}

export interface RunExecutionOptions {
  requireBaseline?: boolean;
  executeCode?: CodeExecutor;
  parentSignal?: AbortSignal;
  reservation?: DeviceReservation;
  suiteId?: string;
  batch?: {
    prepared: PreparedRun;
    session: DeviceSession;
    network: BatchNetworkRuntime;
    id: string;
    environment?: BatchEnvironmentScope;
    preparation: BatchPreparationScope;
  };
  replayTrace?: AgentTrace;
}
