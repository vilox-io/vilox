import type {Service} from '../../../src/service';
import type {InspectionService} from '../../../src/service/inspection';
import type {ProjectCatalog} from '../../../src/service/catalog';
import type {ExecutionService} from '../../../src/service/execution';
import type {workspaceSearch} from '../../../src/workspace-summary';
import type {reportTrace} from '../../../src/report-trace';
export type {ProjectInput} from '@vilox/wright/project';
export type {Device, ScreenTextConfig} from '@vilox/device/protocol';
export type {
  TestPlan,
  TestReport,
  ExplorationTrace,
  Scenario,
  InspectorCommand
} from '@vilox/wright';
export type {Recording} from '../../../src/service/contracts';
export type {WorkspaceCollection, WorkspaceSummaryRow} from '../../../src/workspace-summary';
export type {TrafficDraft} from '../../../src/traffic';
export type Workspace = Awaited<ReturnType<Service['overview']>>;
export type HistorySearch = Awaited<ReturnType<typeof workspaceSearch>>;
export type InspectorState = ReturnType<InspectionService['inspectorState']>;
export type ScreenTextRead = Awaited<ReturnType<InspectionService['debugScreenText']>>;
export type InspectorClose = Awaited<ReturnType<InspectionService['inspectorClose']>>;
export type SourceImport = Awaited<ReturnType<ProjectCatalog['importSource']>>;
export type SuiteExecution = Awaited<ReturnType<ExecutionService['executeSuite']>>;
export type ReportTraceData = Awaited<ReturnType<typeof reportTrace>>;
export type HostDiagnosis = Awaited<ReturnType<typeof import('../../../src/diagnostics').doctor>>;
export type HelperDiagnosis = Awaited<ReturnType<typeof import('../../../src/helper-install').helperStatus>>;
