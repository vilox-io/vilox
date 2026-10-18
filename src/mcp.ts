import {RunInputSchema,RunBatchInputSchema,PlanBatchInputSchema} from './run-input.js';
import {DebugScreenTextInputSchema,DebugSnapshotInputSchema} from './screen-text-input.js';
import {DoctorInputSchema} from './diagnostics.js';
import {PlatformConnectionInputSchema} from '@vilox/device/integration';
import {HarmonyHelperRecoveryInputSchema,HarmonyHelperReconcileInputSchema} from '@vilox/device/integration';
import {ProxyConfigurationSchema} from './proxy-daemon.js';
import {DeviceOperationSchema,systemOperations,ObservationRequestSchema} from '@vilox/device/integration';
import {McpServer} from '@modelcontextprotocol/sdk/server/mcp.js';
import {StdioServerTransport} from '@modelcontextprotocol/sdk/server/stdio.js';
import {z} from 'zod';
import {ActionSchema, CheckSchema, ExplorationInputSchema, InspectorCommandSchema,InspectorProgramStepSchema, ProjectInputSchema, TestRequestInputSchema,RuntimeBindingInputSchema,MockAdmissionInputSchema} from '@vilox/wright';
import path from 'node:path';
import {operationError} from './errors.js';
import {applicationOperations} from '@vilox/device/integration';
import {mcpResult} from './mcp-output.js';
import {connectWorkspace} from './workspace-connection.js';
import type {RemoteWorkspaceOptions} from './remote-workspace.js';
import {productVersion} from './version.js';
import {ProxyAddressInputSchema} from './network-address.js';
import {ConnectionStateInputSchema,ConnectionReconcileInputSchema} from './connection-input.js';
import {IosManualRebootRecoverySchema} from './recovery.js';
import {WorkspaceReadInputSchema,workspaceReadRequest} from './workspace-summary.js';
import {RecordingRunInputSchema} from './service/contracts.js';

const RunInput=RunInputSchema.shape;

export async function serveMcp(root: string,remote?:RemoteWorkspaceOptions) {
  const connection = await connectWorkspace(root,remote);
  const server = new McpServer({name: 'vilox-rune', version: productVersion});
  let closing: Promise<void> | undefined;
  const close = () => closing ??= connection.close();
  server.server.onclose = () => { void close(); };
  const shutdown = () => { void (async () => { try { await server.close(); } finally { await close(); } })().catch(error => { console.error(error instanceof Error ? error.message : String(error)); process.exitCode = 1; }); };
  process.stdin.once('end', shutdown);
  process.stdin.once('close', shutdown);
  process.once('SIGINT', shutdown);
  process.once('SIGTERM', shutdown);

  const result=mcpResult;
  const tool = (
    name: string,
    description: string,
    inputSchema: z.ZodRawShape,
    operation: (input: any) => Promise<unknown>,
    hints: {readOnly?: boolean; openWorld?: boolean} = {},
  ) => server.registerTool(name, {
    description,
    inputSchema,
    annotations: {readOnlyHint: hints.readOnly === true, destructiveHint: hints.readOnly !== true, openWorldHint: hints.openWorld === true},
  } as any, async (input: any) => {
    try { return result(await operation(input)); }
    catch (error) { const detail=operationError(error);return {isError:true,structuredContent:{error:detail},content:[{type:'text' as const,text:JSON.stringify({error:detail})}]}; }
  });

  tool('vilox_device_capabilities','Describe native device operations, input schemas and setup conditions.',{deviceId:z.string().optional()},input=>connection.call('device.operations',input),{readOnly:true});
  tool('vilox_wireless','Discover, pair/connect or forget an Android, iOS or Harmony connection. Stable identity is independent of endpoint. iOS requires the selected actual Apple/usbmux transport; Harmony first anchors the authorized USB identity. No Runner, tmode or replay is implicit.',PlatformConnectionInputSchema.shape,input=>connection.call('device.connection',input),{openWorld:true});
  tool('vilox_helper','Inspect or install the exact shipped Android Run. Installation does not grant system accessibility.',{operation:z.enum(['status','install']),deviceId:z.string()},input=>connection.call('helper.'+input.operation,{deviceId:input.deviceId}),{openWorld:true});
  tool('vilox_proxy','Manage the independently running local proxy. Manual scenes persist across clients; tests use separate sessions. Configuration and control never change phone settings.',{operation:z.enum(['status','start','stop','install','configure','setup','scene','evidence']),configuration:ProxyConfigurationSchema.optional(),scenarioId:z.string().optional(),cursor:z.string().min(1).max(256).optional(),limit:z.number().int().min(1).max(200).optional(),access:z.enum(['loopback','any-client']).optional(),port:z.number().int().min(1024).max(65535).optional()},input=>connection.call('proxy.'+input.operation,input.operation==='configure'?input.configuration:input.operation==='setup'?{access:input.access,port:input.port}:input.operation==='scene'?{scenarioId:input.scenarioId}:input.operation==='evidence'?{cursor:input.cursor,limit:input.limit}:{}),{openWorld:true});
  tool('vilox_run_status','Read persisted Run state or current native history of an existing owned Debug session. Saved status carries observation time; it is not current device readiness.',{id:z.string().optional()},input=>connection.call(input.id?'run.history':'run.status',input.id?{id:input.id}:{}),{readOnly:true});
  tool('vilox_device',[...applicationOperations,...systemOperations].map(operation=>operation.operation+': '+operation.description).join('; '),{request:DeviceOperationSchema},input=>connection.call('device.execute',input.request),{openWorld:true});
  // Thin aliases for the five most common app-level primitives. They route to the
  // same device.execute entry as vilox_device so action_intent/completed, evidence
  // capture and verdict policy are identical; the point is only a Mobile-MCP-style
  // name surface so Claude Desktop users don't have to compose a DeviceOperation
  // schema by hand. Keep the names flat and the schemas narrow.
  tool('vilox_launch','Launch one application and confirm foreground identity.',{deviceId:z.string().min(1),appId:z.string().min(1),restart:z.boolean().optional()},input=>connection.call('device.execute',{operation:'apps.launch',deviceId:input.deviceId,appId:input.appId,...(input.restart===undefined?{}:{restart:input.restart})}),{openWorld:true});
  tool('vilox_foreground','Read the currently foreground native application on one device.',{deviceId:z.string().min(1)},input=>connection.call('device.execute',{operation:'apps.foreground',deviceId:input.deviceId}),{readOnly:true});
  tool('vilox_apps','List installed applications on one device.',{deviceId:z.string().min(1)},input=>connection.call('device.execute',{operation:'apps.list',deviceId:input.deviceId}),{readOnly:true});
  tool('vilox_terminate','Terminate one application through its native platform.',{deviceId:z.string().min(1),appId:z.string().min(1)},input=>connection.call('device.execute',{operation:'apps.terminate',deviceId:input.deviceId,appId:input.appId}),{openWorld:true});
  tool('vilox_press','Press one of the native physical buttons (home, volume_up, volume_down).',{deviceId:z.string().min(1),button:z.enum(['home','volume_up','volume_down'])},input=>connection.call('device.execute',{operation:'buttons.press',deviceId:input.deviceId,button:input.button}),{openWorld:true});
  tool('vilox_doctor', 'Inspect host inventory and tool versions. Specify one deviceId/platform to read only its public preparation facts; never prepare, attach, create a channel, launch a Runner or change settings. Runtime readiness still requires owned native evidence.', DoctorInputSchema.shape, input => connection.call('doctor',input), {readOnly: true});
  tool('vilox_proxy_address','Read the owning computer\'s current LAN proxy destination. DHCP addresses are discovered afresh; ambiguous interfaces require a selection. This does not change phone settings.',ProxyAddressInputSchema.shape,input=>connection.call('network.addresses',input),{readOnly:true});
  tool('vilox_devices', 'List connected Android, iOS, and Harmony devices and simulators.', {}, () => connection.call('devices'), {readOnly: true});
  tool('vilox_state', 'Read complete active operations, device ownership, cleanup and recovery alongside compact history summaries. Default: at most 20 summaries per collection with total counts and explicit nextCursor. Select collection and cursor to browse more; collection and id read one complete saved record. History is live, not a frozen snapshot; storage and evidence are not truncated.', WorkspaceReadInputSchema.shape, input => {const request=workspaceReadRequest(input);return connection.call(request.method,request.input);}, {readOnly: true});
  tool('vilox_profiles', 'List installed Vilox test profiles.', {}, () => connection.call('profile.list'), {readOnly: true});
  tool('vilox_projects', 'List configured intelligent mobile test projects.', {}, () => connection.call('project.list'), {readOnly: true});
  tool('vilox_project_save','Save project settings for future plans and explorations. Existing plans retain their frozen settings.',ProjectInputSchema.shape,input=>connection.call('project.save',input));
  tool('vilox_suites','Read persisted code-suite results, including every target and retry.',{id:z.string().optional()},input=>connection.call(input.id?'suite.get':'suite.list',input.id?{id:input.id}:{}),{readOnly:true});
  tool('vilox_recordings','Read durable Inspector recordings after their device sessions close.',{id:z.string().optional()},input=>connection.call(input.id?'recording.get':'recording.list',input.id?{id:input.id}:{}),{readOnly:true});
  tool('vilox_recording_run','Run a saved recording with explicit expectations through the standard code-suite execution engine. Set restartApp explicitly when replay needs a cold App launch; omission preserves the existing launch policy.',RecordingRunInputSchema.shape,input=>connection.call('recording.run',input),{openWorld:true});
  tool('vilox_export_report','Export a report, evidence files and integrity manifest into a new directory on the owning host.',{id:z.string().min(1),directory:z.string().min(1)},input=>connection.call('report.export',input));
  tool('vilox_scenarios', 'List immutable network fixture scenarios.', {}, () => connection.call('scenario.list'), {readOnly: true});
  tool('vilox_admit_mock','Validate one frozen plan/Scenario with the native offline codec before device use. Does not activate Mock, start a proxy or evaluate business acceptance.',MockAdmissionInputSchema.shape,input=>connection.call('scenario.admit',input));
  tool('vilox_screen_text','Read OCR from a fresh original screen in an existing owned Debug or Inspector session. Optional queries share one capture; with pollIntervalMs, wait for all positive text queries in the same frame within timeoutMs. No input target, absence, image readiness, native coverage or business verdict is inferred.',DebugScreenTextInputSchema.shape,input=>connection.call('debug.screen-text',input),{readOnly:true});
  tool('vilox_snapshot','Read one declared native/image observation with optional same-frame OCR configurations in an existing owned Debug or Inspector session. Duplicate configs are recognized once. Every call captures anew. The receipt is historical evidence; it issues no input target or business verdict and preserves unknown input state.',DebugSnapshotInputSchema.shape,input=>connection.call('debug.snapshot',input),{readOnly:true});
  tool('vilox_test','Collect and run ViloxWright code tests through the same Service, Device and evidence engine.',{
    agentCache:z.enum(['strict','fallback','semantic','off']).optional(),config:z.string().default('vilox.config.ts'),grep:z.string().optional(),tags:z.array(z.string()).optional(),shard:z.object({index:z.number().int().positive(),total:z.number().int().positive()}).optional(),variables:z.record(z.string(),z.string()).optional(),
  },input=>connection.call('suite.execute',{config:remote?input.config:path.resolve(input.config),selection:{agentCache:input.agentCache,grep:input.grep,tags:input.tags,shard:input.shard,variables:input.variables}}),{openWorld:true});
  tool('vilox_plan', 'Create a reviewed, immutable TestPlan from an explicit project and request. Supplied source paths are imported as evidence.', {
    project: ProjectInputSchema.optional(),
    request: TestRequestInputSchema,
    sourcePaths: z.array(z.string().min(1)).max(20).default([]),
  }, async input => {
    const sourceIds = [...input.request.sourceIds];
    for (const sourcePath of input.sourcePaths) sourceIds.push((await connection.call('source.import', {path: sourcePath}) as {sourceId: string}).sourceId);
    return connection.call('plan.create', {project: input.project, request: {...input.request, sourceIds}});
  }, {openWorld: true});
  tool('vilox_prepare_batch','Prepare explicit requests for one project together, freezing the PB graph once. Existing immutable plans can be reused with different bound Scenarios in vilox_run_batch.',PlanBatchInputSchema.shape,input=>connection.call('plan.batch',input),{openWorld:true});
  tool('vilox_explore', 'Run bounded model-guided exploration on one exact device. The model may choose semantic actions but cannot write a test verdict.', ExplorationInputSchema.shape,
    input => connection.call('exploration.execute', input), {openWorld: true});
  tool('vilox_freeze', 'Freeze one completed exploration into a deterministic TestPlan using explicit reviewed checks.', {
    explorationId: z.string().min(1),
    title: z.string().min(1).max(200),
    checks: z.array(CheckSchema).min(1).max(200),
    sourceIds: z.array(z.string()).optional(),
  }, input => connection.call('exploration.freeze', input), {openWorld: true});
  tool('vilox_exploration_report','Read a reviewable Explorer summary, graph tree and failure review. Exploration evidence is not a business verdict.',{id:z.string().min(1)},input=>connection.call('exploration.report',input),{readOnly:true});
  tool('vilox_runtime_bind','Freeze an explicit runtime route and device for an existing immutable TestDefinition. This does not operate the device or start the proxy.',RuntimeBindingInputSchema.shape,input=>connection.call('runtime.bind',input));
  tool('vilox_runtime_binding','Read the immutable environment binding for a TestDefinition.',{id:z.string()},input=>connection.call('runtime.binding',input));
  tool('vilox_execution_receipt','Read the installation, device ownership and network binding recorded for an attempt.',{id:z.string()},input=>connection.call('runtime.receipt',input));
  tool('vilox_replay_profiles','List or read saved strict/semantic Agent replay profiles. Profiles are views over Wright traces; execution still uses the ordinary RunCoordinator and never creates a second Runner.',{operation:z.enum(['list','get']),id:z.string().optional()},input=>connection.call(input.operation==='get'?'replay.profile.get':'replay.profile.list',input.operation==='get'?{id:input.id}:{}),{readOnly:true});
  tool('vilox_replay','Execute one saved replay profile through the normal frozen plan and DeviceSession. Strict replay stops before input when identity, start state or anchors drift; unknown input is never replayed.',{traceId:z.string().min(1),planId:z.string().min(1),deviceId:z.string().min(1),caseIds:z.array(z.string().min(1)).min(1),captureNetwork:z.boolean().optional(),captureVideo:z.boolean().optional(),restartApp:z.boolean().default(false)},input=>connection.call('replay.profile.run',input),{openWorld:true});
  tool('vilox_acceptance_capsule','Read the immutable readiness and evidence summary for a report. It reports blockers and next actions but never upgrades business acceptance.',{reportId:z.string().min(1)},input=>connection.call('acceptance.capsule',input),{readOnly:true});
  tool('vilox_run', 'Execute selected frozen plan cases on one exact device, retain evidence, and produce a TestReport. For multiple prepared Mock inputs use vilox_run_batch to retain device/network sessions. Actions are never replayed after an unknown outcome.', RunInput,
    input => connection.call('run.execute', input), {openWorld: true});
  tool('vilox_run_batch','Run all prepared plan/device/Scenario inputs in one bounded operation. Inputs on each device execute in order; different devices run concurrently. Reuse the native session and listener, atomically activate each Mock with isolated evidence, and return compact report links. Plans and Scenarios must already be saved; no action is replayed after an unknown outcome.',RunBatchInputSchema.shape,input=>connection.call('run.batch',input),{openWorld:true});
  tool('vilox_traffic_page','Read paged, run-owned traffic evidence through Service. Flow bodies remain controlled evidence and client IP remains a scoped transport fact.',{runId:z.string().min(1),offset:z.number().int().nonnegative().default(0),limit:z.number().int().min(1).max(200).default(50),host:z.string().optional(),method:z.string().optional(),ruleId:z.string().optional()},input=>connection.call('traffic.page',input),{readOnly:true});
  tool('vilox_traffic_flow','Read one exact run-owned Flow detail and its terminal/decoder facts.',{runId:z.string().min(1),flowId:z.string().min(1)},input=>connection.call('traffic.flow',input),{readOnly:true});
  tool('vilox_traffic_draft','Create a Draft Rule from one run-owned Flow. This is not activation and does not change the active Scenario.',{runId:z.string().min(1),flowId:z.string().min(1),projectId:z.string().min(1),name:z.string().optional()},input=>connection.call('traffic.draft',input),{openWorld:true});
  tool('vilox_traffic_dry_run','Validate a Draft Rule before activation and return explicit losses/errors.',{id:z.string().min(1)},input=>connection.call('traffic.dry-run',input),{readOnly:true});
  tool('vilox_traffic_draft_update','Update a Draft Rule JSON body. Updating never activates a rule; run dry-run first.',{id:z.string().min(1),rule:z.unknown()},input=>connection.call('traffic.draft.update',input),{openWorld:true});
  tool('vilox_traffic_activate','Activate a dry-run-passing Draft Rule as an immutable Scenario with an activation receipt.',{id:z.string().min(1),name:z.string().min(1).max(200),caseIds:z.array(z.string().min(1)).default([]),strictHosts:z.array(z.string()).default([])},input=>connection.call('traffic.activate',input),{openWorld:true});
  tool('vilox_traffic_import','Import Hassan/bmitm-style mappings into loss-aware Draft candidates. Import never activates rules.',{projectId:z.string().min(1),items:z.array(z.unknown()).min(1).max(500)},input=>connection.call('traffic.import',input),{openWorld:true});
  tool('vilox_proxy_workspace','Read the Service-owned capture workspace: proxy owner, CA fingerprint, route, active selection, cleanup and explicit blockers.',{},input=>connection.call('proxy.workspace',input),{readOnly:true});
  tool('vilox_batches','Read durable batch progress, report links, unexecuted inputs and cleanup status.',{id:z.string().optional()},input=>connection.call(input.id?'batch.get':'batch.list',input.id?{id:input.id}:{}),{readOnly:true});
  tool('vilox_regress', 'Execute a frozen plan against a prior report and report verdict changes with new device evidence.', {
    ...RunInput,
    baselineReportId: z.string().min(1),
  }, input => connection.call('regress.execute', input), {openWorld: true});
  tool('vilox_cleanup','Retry live cleanup or reconcile an abandoned device owner from pendingRecovery. released is false while any resource cleanup remains unconfirmed.',{id:z.string().min(1)},input=>connection.call('cleanup.retry',input));
  tool('vilox_harmony_recover','Explicitly uninstall only dev.vilox.helper to recover one departed screenshot owner. Requires the original lease, session, capture hash and explicit component-removal confirmation. Never resolves unknown UI input or replays an uninstall; the helper must be reinstalled before future capture.',HarmonyHelperRecoveryInputSchema.shape,input=>connection.call('cleanup.harmony.helper',input),{openWorld:true});
  tool('vilox_harmony_reconcile','Read native package-removal events for the exact earlier unresolved Helper removal. An operator may explicitly select a provenance-reviewed archived native log with its frozen hash; never silently substitute old evidence after a missing current read. Does not uninstall, install or start a Runner. Requires one matching system event, current receiver/clock/package identity and no unknown UI input; preserves the original unknown request.',HarmonyHelperReconcileInputSchema.shape,input=>connection.call('cleanup.harmony.helper.reconcile',input));
  tool('vilox_connection','Inspect an existing owner channel without native reads, or explicitly reconcile its Android Helper channel. Reconciliation allocates one different no-rebind port and sends health once; it never pairs, prepares, restarts or replays input. Pending requests require recoveryProtocol 1 settlement/fencing of the original requestId; idle alone is insufficient. Unknown results and leases remain; close/cleanup is separate.',{
    operation:z.enum(['state','reconcile']),id:ConnectionStateInputSchema.shape.id,requestId:ConnectionReconcileInputSchema.shape.requestId.optional(),expectedGeneration:ConnectionReconcileInputSchema.shape.expectedGeneration.optional(),expectedHelperInstance:ConnectionReconcileInputSchema.shape.expectedHelperInstance.optional(),
  },input=>input.operation==='state'?connection.call('connection.state',ConnectionStateInputSchema.parse({id:input.id})):connection.call('connection.reconcile',ConnectionReconcileInputSchema.parse({id:input.id,requestId:input.requestId,expectedGeneration:input.expectedGeneration,expectedHelperInstance:input.expectedHelperInstance})),{openWorld:true});
  tool('vilox_ios_recover','Explicitly reconcile the exact departed iPhone Runner journals by one normal full device reboot. Requires current pendingRecovery.native journal hashes and a unique requestId. Lost outcomes are retained and never redispatched; first unlock may require the operator.',{deviceId:z.string().min(1),requestId:z.string().min(1),journals:z.record(z.string(),z.string())},input=>connection.call('cleanup.ios.reboot',input),{openWorld:true});
  tool('vilox_ios_manual_recover','Reconcile an exact earlier unknown iPhone reboot after the operator has already rebooted the phone. This never reboots or starts a Runner: it requires the exact journal hashes, the superseded unknown request, current first-unlock/readback facts, no current WDA/Vilox process and explicit operator confirmation; historical journals are preserved and a separate lower-confidence receipt is written.',IosManualRebootRecoverySchema.shape,input=>connection.call('cleanup.ios.manual-reboot',input),{openWorld:true});
  tool('vilox_cancel','Request cancellation of an active planning, run, batch, suite, or exploration. In-flight device work is allowed to settle before cleanup; no action is replayed.',{id:z.string().min(1)},input=>connection.call('operation.cancel',input));
  tool('vilox_report', 'Read a report, or its linked action/observation/assertion evidence timeline.', {id: z.string().min(1),trace:z.boolean().default(false)}, input => connection.call(input.trace?'report.trace':'report.get', {id:input.id}), {readOnly: true});
  tool('vilox_inspect','Inspect one live App, select semantic elements, execute guarded actions, and generate a ViloxWright test through the same device lease.',{
    operation:z.enum(['start','observe','act','batch','close']),sessionId:z.string().optional(),deviceId:z.string().optional(),appId:z.string().optional(),restartApp:z.boolean().optional(),title:z.string().optional(),command:InspectorCommandSchema.optional(),steps:z.array(InspectorProgramStepSchema).min(1).max(20).optional(),timeoutMs:z.number().int().min(1000).max(120000).optional(),
  },async input=>{
    if(input.operation==='start')return connection.call('inspector.start',{deviceId:input.deviceId,appId:input.appId,restartApp:input.restartApp,title:input.title});
    if(input.operation==='observe')return connection.call('inspector.observe',{sessionId:input.sessionId,screenshot:true,tree:true});
    if(input.operation==='act')return connection.call('inspector.act',{sessionId:input.sessionId,command:input.command});
    if(input.operation==='batch')return connection.call('inspector.batch',{sessionId:input.sessionId,steps:input.steps,timeoutMs:input.timeoutMs});
    return connection.call('inspector.close',{sessionId:input.sessionId});
  },{openWorld:true});
  tool('vilox_debug', 'Run one bounded manual device session: start an App, attach to the exact current native window without launching an App, observe, perform one guarded action, or close. Attach requires the current appId and does not accept restartApp. Use the current observationId; failed actions are not replayed.', {
    operation: z.enum(['start', 'attach', 'observe', 'act', 'close']),
    sessionId: z.string().optional(),
    deviceId: z.string().optional(),
    appId: z.string().optional(),
    restartApp: z.boolean().optional(),
    screenshot: z.boolean().optional(),
    tree: z.boolean().optional(),
    completeTree:z.boolean().optional(),
    request:ObservationRequestSchema.optional(),
    sinceObservationId:z.string().optional(),
    action: ActionSchema.optional(),
  }, async input => {
    if (input.operation === 'attach') {
      if(input.restartApp!==undefined)throw new Error('Attaching a current window does not accept restartApp');
      return connection.call('debug.attach', {deviceId:input.deviceId,appId:input.appId,screenshot:input.screenshot,tree:input.tree,request:input.request});
    }
    if (input.operation === 'start') return connection.call('debug.start', {deviceId: input.deviceId, appId: input.appId, restartApp: input.restartApp,screenshot:input.screenshot,tree:input.tree,request:input.request});
    if (input.operation === 'observe') return connection.call('debug.observe', {sessionId: input.sessionId, screenshot: input.screenshot, tree: input.tree,completeTree:input.completeTree,sinceObservationId:input.sinceObservationId,request:input.request});
    if (input.operation === 'act') return connection.call('debug.act', {sessionId: input.sessionId, action: input.action,screenshot:input.screenshot,tree:input.tree,request:input.request});
    return connection.call('debug.close', {sessionId: input.sessionId});
  }, {openWorld: true});
  tool('vilox_screen','Open or poll the memory-only live screen for an existing Vilox debug/Inspector session. Continuous platform streams do not add XML reads; snapshot-only sources remain serialized with device actions. Pause clears retained pixels.',{
    sessionId:z.string().min(1),action:z.enum(['start','frame','pause','resume','stop']),streamId:z.string().min(1).optional(),afterSequence:z.number().int().nonnegative().optional(),lastEventId:z.number().int().nonnegative().optional(),timeoutMs:z.number().int().min(100).max(10000).optional(),
  },input=>connection.call('debug.screen',input),{readOnly:true});

  try {
    await server.connect(new StdioServerTransport());
    return {server, close: async () => { await server.close(); await close(); }};
  } catch (error) {
    try { await close(); } catch (cleanup) { throw new AggregateError([error, cleanup], 'MCP startup and cleanup failed'); }
    throw error;
  }
}
