import type {Device,RunEvent,NetworkObservation,EvidenceBundle,Project,Scenario} from './contracts.js';
import type {DeviceAllocator,DeviceReservation,DeviceSession,Driver} from '@vilox/device/integration';
import type {CodeExecutor} from './execution.js';
import type {FixtureCompiler} from './planning.js';
import type {VerdictEngine} from './verdict.js';
import type {ReportBuilder} from './reporting.js';
import type {ExplorationModel,ObservationReviewer,ObservationQuerier,TimelineQuerier,GroundingModel} from './model.js';
import type {BatchEnvironmentScope} from './batch-environment.js';
import type {BatchPreparationScope} from './batch-preparation.js';
import type {ScreenTextProvider} from '@vilox/device/integration';
import type {DeviceOwnership} from '@vilox/device/integration';
import type {MockAdmissionResult} from './network-admission.js';

export interface ArtifactStore {
  file(...parts: string[]): string;
  put(kind: string, key: string, value: unknown, immutable?: boolean): Promise<void>;
  get<T>(kind: string, key: string): Promise<T>;
  event(ownerId: string, type: string, data: unknown): Promise<RunEvent>;
  events(ownerId: string): Promise<RunEvent[]>;
  blob(ownerId: string, name: string, data: string | Uint8Array): Promise<string>;
  readArtifact?(relative:string):Promise<Uint8Array>;
}
export interface TrafficProvider {
  receipt?():Record<string,unknown>|undefined;
  start(): Promise<void>;
  beginCase?():Promise<void>;
  snapshot(): Promise<NetworkObservation>;
  close(): Promise<void>;
}
export type ScreenTextProviderFactory=(ownership:DeviceOwnership)=>ScreenTextProvider;
export interface RunCoordinatorOptions {
  screenTextProviderFactory?:ScreenTextProviderFactory;
  reservation?:DeviceReservation;
  /** The batch owns and eventually closes this session; attempts release only
   * resources registered under their own attempt ID. */
  session?:DeviceSession;
  batchId?:string;
  batchEnvironment?:BatchEnvironmentScope;
  batchPreparation?:BatchPreparationScope;
  environmentSignature?:string;
  mockAdmission?:MockAdmissionResult;
  signal?:AbortSignal;
  executeCode?:CodeExecutor;
  onCleanupPending?:(id:string,device:Device,completion:Promise<void>)=>void;
  onCleanupFailure?:(id:string,session:DeviceSession)=>void;
  deviceAllocator?: DeviceAllocator;
  fixtureCompiler?: FixtureCompiler;
  verdictEngine?: VerdictEngine;
  reportBuilder?: ReportBuilder;
  trafficFactory?: (store: ArtifactStore, attemptId: string, device: Device, driver: Driver, project: Project, scenario?: Scenario) => TrafficProvider|undefined;
  secretResolver?: (name:string,project:Project)=>string|undefined;
  model?: ExplorationModel & Partial<ObservationReviewer&ObservationQuerier&TimelineQuerier&GroundingModel>;
}
