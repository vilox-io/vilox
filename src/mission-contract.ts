import type {Device} from './contracts.js';
import type {BuildSelection} from './app-build-contract.js';
import type {ExecutionMode} from './execution-mode.js';
export interface Mission extends BuildSelection {
 id:string;projectId:string;sourceId:string;request:string;createdAt:string;ownerPid:number;endedAt?:string;executionMode?:ExecutionMode;
 status:'planned'|'running'|'waiting_device'|'needs_input'|'partial'|'completed'|'blocked'|'cancelled';
 stage:'understanding'|'designing'|'exploring'|'data'|'verifying'|'report';
 device?:Device;autoData:boolean;captureNetwork:boolean;allowAccountActions:boolean;maxCases:number;attachmentSourceIds?:string[];
 executeAfterPlan?:{device:Device;captureNetwork:boolean;autoData:boolean;allowAccountActions:boolean};executionMissionId?:string;
 seedScenarioIds?:string[];
 workId?:string;autoExecute?:boolean;initialEvidenceRunIds?:string[];sampleIds?:string[];
 fullSourcePlan?:boolean;planningBatchSize?:number;planningSuiteIds?:string[];planningTotal?:number;planningProcessed?:number;
 planningCaseCount?:number;planningCaseTitles?:string[];
 analysisId?:string;suiteId?:string;executionSuiteId?:string;activeTaskId?:string;
 inheritedGaps?:string[];
 executionPackageId?:string;parentMissionId?:string;parentRelation?:'plan'|'replay';replayCaseIds?:string[];
 taskIds:string[];discoveryRunIds:string[];runIds:string[];scenarioIds:string[];
 verdict:string;summary?:string;gaps:string[];timeline:{stage:string;at:string;message:string}[];
}
