import type {Observation} from '@vilox/wright';
import type {DeviceSession, Driver, DeviceFrameSource} from '@vilox/device/integration';
import type {Device} from '@vilox/device/protocol';

export interface DebugSession {
  id: string;
  device: Device;
  appId: string;
  connection: 'launch' | 'attach';
  driver: Driver;
  observation: Observation;
  startedAt: string;
  needsObservation: boolean;
  observationError?: string;
  outcomeUnknown: boolean;
  screenTextCleanupPending?: boolean;
  owner: DeviceSession;
  inspector?: {title: string; lines: string[]};
  inspectorBatch?: InspectorBatchProgress;
  screen?: DebugScreen;
}

export interface InspectorBatchProgress {
  id: string;
  deadline: number;
  dispatched: number[];
  rejected: number[];
  unknown: number[];
  settled: number[];
  results: {step: number; observationId: string; recordedSteps: number}[];
  inFlight?: {
    step: number;
    stage: 'queued' | 'observation' | 'action' | 'post_action_observation' | 'recording';
  };
  complete: boolean;
  stopReason?: string;
  stoppedAt?: number;
  error?: string;
}

export interface InspectorExecution {
  readonly nativeDeadline: number;
  assertBudget(): void;
  stage(stage: NonNullable<InspectorBatchProgress['inFlight']>['stage']): void;
  dispatched(): void;
  settled(): void;
  failed(dispatched: false | 'unknown'): void;
}

export interface DebugScreen {
  source?: DeviceFrameSource;
  streamId: string;
  paused: boolean;
  stopped: boolean;
  registered: boolean;
  tail: Promise<void>;
  events: {
    id: number;
    kind: 'tap' | 'drag';
    at: string;
    point?: {x: number; y: number};
    from?: {x: number; y: number};
    to?: {x: number; y: number};
  }[];
  eventSequence: number;
  leaseTimer?: ReturnType<typeof setTimeout>;
  cleanupPending?: boolean;
}
