import type {CheckResult,TestCase} from './contracts.js';
import type {Mission} from './mission-contract.js';
export type ItemState='passed'|'failed'|'blocked'|'inconclusive'|'running'|'not_run';
export interface ReviewAttempt {runId:string;resultIndex:number|null;at:string;state:ItemState;checks:CheckResult[];error?:string;}
export interface ReviewItem {id:string;caseId:string;title:string;testCase:TestCase;scenario?:{id:string;name:string;hash:string};state:ItemState;reason?:string;attempts:ReviewAttempt[];replayable:boolean;}
export interface MissionReview {mission:Mission;analysis?:{summary:string;requirements:{id:string;title:string;sourceId:string;quote:string;expected:string;basis:string}[];context?:{provider?:string;knowledgeStatus?:string;routeIds?:string[];knowledgeReads?:{documentId:string;title?:string;full:boolean;blocks:number[]}[];limitations?:string[]}};items:ReviewItem[];counts:Record<ItemState,number>;gaps:string[];explorationRuns:{id:string;at:string;verdict:string}[];replay:{available:boolean;selectable:boolean;reason?:string;requiresAccountConfirmation:boolean};related:{id:string;createdAt:string;status:string;verdict:string;parentMissionId?:string}[];}
