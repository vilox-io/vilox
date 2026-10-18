import type {Service} from '../../../src/service';
import type {ProjectCatalog} from '../../../src/service/catalog';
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
export type {Recording, SuiteExecutionResult as SuiteExecution} from '../../../src/service/contracts';
export type {InspectorState, ScreenTextRead, InspectorClose} from '../../../src/service/inspection';
export type {WorkspaceCollection, WorkspaceSummaryRow} from '../../../src/workspace-summary';
export type {TrafficDraft} from '../../../src/traffic';
export type Workspace = Awaited<ReturnType<Service['overview']>>;
export type HistorySearch = Awaited<ReturnType<typeof workspaceSearch>>;
export type SourceImport = Awaited<ReturnType<ProjectCatalog['importSource']>>;
export type ReportTraceData = Awaited<ReturnType<typeof reportTrace>>;
export type HostDiagnosis = Awaited<ReturnType<typeof import('../../../src/diagnostics').doctor>>;
export type HelperDiagnosis = Awaited<ReturnType<typeof import('../../../src/helper-install').helperStatus>>;
