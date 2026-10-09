import {RunInputSchema} from './run-input.js';
import {DeviceOperationSchema,systemOperations} from '@vela/device/integration';
import {McpServer} from '@modelcontextprotocol/sdk/server/mcp.js';
import {StdioServerTransport} from '@modelcontextprotocol/sdk/server/stdio.js';
import {z} from 'zod';
import {ActionSchema, CheckSchema, ExplorationInputSchema, InspectorCommandSchema,InspectorProgramStepSchema, ProjectInputSchema, TestRequestInputSchema,runConfig} from '@vela/wright';
import path from 'node:path';
import {operationError} from './errors.js';
import {applicationOperations} from '@vela/device/integration';
import {mcpResult} from './mcp-output.js';
import {connectWorkspace} from './workspace-connection.js';
import type {RemoteWorkspaceOptions} from './remote-workspace.js';
import {productVersion} from './version.js';

const RunInput=RunInputSchema.shape;

export async function serveMcp(root: string,remote?:RemoteWorkspaceOptions) {
  const connection = await connectWorkspace(root,remote);
  const server = new McpServer({name: 'vela-runtime', version: productVersion});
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

  tool('vela_device_capabilities','Describe native device operations, input schemas and setup conditions.',{deviceId:z.string().optional()},input=>connection.call('device.operations',input),{readOnly:true});
  tool('vela_device',[...applicationOperations,...systemOperations].map(operation=>operation.operation+': '+operation.description).join('; '),{request:DeviceOperationSchema},input=>connection.call('device.execute',input.request),{openWorld:true});
  // Thin aliases for the five most common app-level primitives. They route to the
  // same device.execute entry as vela_device so action_intent/completed, evidence
  // capture and verdict policy are identical; the point is only a Mobile-MCP-style
  // name surface so Claude Desktop users don't have to compose a DeviceOperation
  // schema by hand. Keep the names flat and the schemas narrow.
  tool('vela_launch','Launch one application and confirm foreground identity.',{deviceId:z.string().min(1),appId:z.string().min(1),restart:z.boolean().optional()},input=>connection.call('device.execute',{operation:'apps.launch',deviceId:input.deviceId,appId:input.appId,...(input.restart===undefined?{}:{restart:input.restart})}),{openWorld:true});
  tool('vela_foreground','Read the currently foreground native application on one device.',{deviceId:z.string().min(1)},input=>connection.call('device.execute',{operation:'apps.foreground',deviceId:input.deviceId}),{readOnly:true});
  tool('vela_apps','List installed applications on one device.',{deviceId:z.string().min(1)},input=>connection.call('device.execute',{operation:'apps.list',deviceId:input.deviceId}),{readOnly:true});
  tool('vela_terminate','Terminate one application through its native platform.',{deviceId:z.string().min(1),appId:z.string().min(1)},input=>connection.call('device.execute',{operation:'apps.terminate',deviceId:input.deviceId,appId:input.appId}),{openWorld:true});
  tool('vela_press','Press one of the native physical buttons (home, volume_up, volume_down).',{deviceId:z.string().min(1),button:z.enum(['home','volume_up','volume_down'])},input=>connection.call('device.execute',{operation:'buttons.press',deviceId:input.deviceId,button:input.button}),{openWorld:true});
  tool('vela_doctor', 'Inspect local tools, platform drivers, connected devices, and current readiness without running a test.', {}, () => connection.call('doctor'), {readOnly: true});
  tool('vela_devices', 'List connected Android, iOS, and Harmony devices and simulators.', {}, () => connection.call('devices'), {readOnly: true});
  tool('vela_state', 'Read Vela projects, intelligent explorations, plans, attempts, reports, active operations and debug sessions.', {}, () => connection.call('workspace.state'), {readOnly: true});
  tool('vela_profiles', 'List installed Vela test profiles.', {}, () => connection.call('profile.list'), {readOnly: true});
  tool('vela_projects', 'List configured intelligent mobile test projects.', {}, () => connection.call('project.list'), {readOnly: true});
  tool('vela_project_save','Save project settings for future plans and explorations. Existing plans retain their frozen settings.',ProjectInputSchema.shape,input=>connection.call('project.save',input));
  tool('vela_suites','Read persisted code-suite results, including every target and retry.',{id:z.string().optional()},input=>connection.call(input.id?'suite.get':'suite.list',input.id?{id:input.id}:{}),{readOnly:true});
  tool('vela_recordings','Read durable Inspector recordings after their device sessions close.',{id:z.string().optional()},input=>connection.call(input.id?'recording.get':'recording.list',input.id?{id:input.id}:{}),{readOnly:true});
  tool('vela_recording_run','Run a saved recording with explicit expectations through the standard code-suite execution engine.',{id:z.string().min(1),deviceId:z.string().min(1),project:ProjectInputSchema},input=>connection.call('recording.run',input),{openWorld:true});
  tool('vela_export_report','Export a report, evidence files and integrity manifest into a new directory on the owning host.',{id:z.string().min(1),directory:z.string().min(1)},input=>connection.call('report.export',input));
  tool('vela_scenarios', 'List immutable network fixture scenarios.', {}, () => connection.call('scenario.list'), {readOnly: true});
  tool('vela_test','Collect and run VelaWright code tests through the same Service, Device and evidence engine.',{
    agentCache:z.enum(['strict','fallback','semantic','off']).optional(),config:z.string().default('vela.config.ts'),grep:z.string().optional(),tags:z.array(z.string()).optional(),shard:z.object({index:z.number().int().positive(),total:z.number().int().positive()}).optional(),variables:z.record(z.string(),z.string()).optional(),
  },input=>connection.call('suite.execute',{config:remote?input.config:path.resolve(input.config),selection:{agentCache:input.agentCache,grep:input.grep,tags:input.tags,shard:input.shard,variables:input.variables}}),{openWorld:true});
  tool('vela_plan', 'Create a reviewed, immutable TestPlan from an explicit project and request. Supplied source paths are imported as evidence.', {
    project: ProjectInputSchema.optional(),
    request: TestRequestInputSchema,
    sourcePaths: z.array(z.string().min(1)).max(20).default([]),
  }, async input => {
    const sourceIds = [...input.request.sourceIds];
    for (const sourcePath of input.sourcePaths) sourceIds.push((await connection.call('source.import', {path: sourcePath}) as {sourceId: string}).sourceId);
    return connection.call('plan.create', {project: input.project, request: {...input.request, sourceIds}});
  }, {openWorld: true});
  tool('vela_explore', 'Run bounded model-guided exploration on one exact device. The model may choose semantic actions but cannot write a test verdict.', ExplorationInputSchema.shape,
    input => connection.call('exploration.execute', input), {openWorld: true});
  tool('vela_freeze', 'Freeze one completed exploration into a deterministic TestPlan using explicit reviewed checks.', {
    explorationId: z.string().min(1),
    title: z.string().min(1).max(200),
    checks: z.array(CheckSchema).min(1).max(200),
    sourceIds: z.array(z.string()).optional(),
  }, input => connection.call('exploration.freeze', input), {openWorld: true});
  tool('vela_run', 'Execute selected frozen plan cases on one exact device, retain evidence, and produce a TestReport. Actions are never replayed after an unknown outcome.', RunInput,
    input => connection.call('run.execute', input), {openWorld: true});
  tool('vela_regress', 'Execute a frozen plan against a prior report and report verdict changes with new device evidence.', {
    ...RunInput,
    baselineReportId: z.string().min(1),
  }, input => connection.call('regress.execute', input), {openWorld: true});
  tool('vela_cleanup','Retry live cleanup or reconcile an abandoned device owner from pendingRecovery. released is false while any resource cleanup remains unconfirmed.',{id:z.string().min(1)},input=>connection.call('cleanup.retry',input));
  tool('vela_cancel','Request cancellation of an active planning, run, suite, or exploration. In-flight device work is allowed to settle before cleanup; no action is replayed.',{id:z.string().min(1)},input=>connection.call('operation.cancel',input));
  tool('vela_report', 'Read a report, or its linked action/observation/assertion evidence timeline.', {id: z.string().min(1),trace:z.boolean().default(false)}, input => connection.call(input.trace?'report.trace':'report.get', {id:input.id}), {readOnly: true});
  tool('vela_inspect','Inspect one live App, select semantic elements, execute guarded actions, and generate a VelaWright test through the same device lease.',{
    operation:z.enum(['start','observe','act','batch','close']),sessionId:z.string().optional(),deviceId:z.string().optional(),appId:z.string().optional(),restartApp:z.boolean().optional(),title:z.string().optional(),command:InspectorCommandSchema.optional(),steps:z.array(InspectorProgramStepSchema).min(1).max(20).optional(),timeoutMs:z.number().int().min(1000).max(120000).optional(),
  },async input=>{
    if(input.operation==='start')return connection.call('inspector.start',{deviceId:input.deviceId,appId:input.appId,restartApp:input.restartApp,title:input.title});
    if(input.operation==='observe')return connection.call('inspector.observe',{sessionId:input.sessionId,screenshot:true,tree:true});
    if(input.operation==='act')return connection.call('inspector.act',{sessionId:input.sessionId,command:input.command});
    if(input.operation==='batch')return connection.call('inspector.batch',{sessionId:input.sessionId,steps:input.steps,timeoutMs:input.timeoutMs});
    return connection.call('inspector.close',{sessionId:input.sessionId});
  },{openWorld:true});
  tool('vela_debug', 'Run one bounded manual device session: start, observe, perform one guarded action, or close. Use the current observationId; failed actions are not replayed.', {
    operation: z.enum(['start', 'observe', 'act', 'close']),
    sessionId: z.string().optional(),
    deviceId: z.string().optional(),
    appId: z.string().optional(),
    restartApp: z.boolean().optional(),
    screenshot: z.boolean().optional(),
    tree: z.boolean().optional(),
    completeTree:z.boolean().optional(),
    sinceObservationId:z.string().optional(),
    action: ActionSchema.optional(),
  }, async input => {
    if (input.operation === 'start') return connection.call('debug.start', {deviceId: input.deviceId, appId: input.appId, restartApp: input.restartApp,screenshot:input.screenshot,tree:input.tree});
    if (input.operation === 'observe') return connection.call('debug.observe', {sessionId: input.sessionId, screenshot: input.screenshot, tree: input.tree,completeTree:input.completeTree,sinceObservationId:input.sinceObservationId});
    if (input.operation === 'act') return connection.call('debug.act', {sessionId: input.sessionId, action: input.action,screenshot:input.screenshot,tree:input.tree});
    return connection.call('debug.close', {sessionId: input.sessionId});
  }, {openWorld: true});
  tool('vela_screen','Open or poll the memory-only live screen for an existing Vela debug/Inspector session. Continuous platform streams do not add XML reads; snapshot-only sources remain serialized with device actions. Pause clears retained pixels.',{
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
