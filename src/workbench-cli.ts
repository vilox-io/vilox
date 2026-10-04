import {parseArgs} from 'node:util';
import {readFile} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {fileURLToPath} from 'node:url';
import {parseExactJSON} from '@vela/wright';
import {connectWorkspace} from './workspace-connection.js';

const help = `Vela — intelligent mobile testing

Commands:
  vela doctor [--home PATH]
  vela profiles [--home PATH]
  vela plan --file REQUEST.json [--home PATH]
  vela explore --file EXPLORATION.json [--home PATH]
  vela freeze --file FREEZE.json [--home PATH]
  vela run --plan PLAN_ID --device DEVICE_ID [--cases A,B] [--scenario ID] [--network] [--video]
  vela regress --plan PLAN_ID --device DEVICE_ID --baseline REPORT_ID [run options]
  vela report REPORT_ID [--home PATH]
  vela debug devices
  vela debug observe --device DEVICE_ID --app-id APP_ID [--restart]
  vela debug run --device DEVICE_ID --app-id APP_ID --file ACTIONS.json [--restart]
  vela mcp [--home PATH]

REQUEST.json contains {project?, request, sourcePaths?}. EXPLORATION.json contains {project?, exploration}.
FREEZE.json contains {explorationId,title,checks,sourceIds?}. Actions are device Action objects;
the current observationId is inserted when the field is omitted.`;

const print = (value: unknown) => console.log(JSON.stringify(value, null, 2));

export async function main(argv: string[]) {
  const localAssets = fileURLToPath(new URL('../bin/', import.meta.url));
  process.env.VELA_DEVICE_ASSETS ??= localAssets;
  process.env.VELA_IOS_WDA_ROOT ??= path.join(localAssets, 'ios-wda');
  const {values, positionals} = parseArgs({
    args: argv,
    allowPositionals: true,
    options: {
      home: {type: 'string'},
      file: {type: 'string'},
      plan: {type: 'string'},
      device: {type: 'string'},
      cases: {type: 'string'},
      scenario: {type: 'string'},
      baseline: {type: 'string'},
      network: {type: 'boolean'},
      video: {type: 'boolean'},
      restart: {type: 'boolean'},
      'app-id': {type: 'string'},
      help: {type: 'boolean'},
    },
  });
  const command = positionals[0] ?? 'help';
  if (command === 'help' || values.help) { console.log(help); return; }
  const root = path.resolve(values.home ?? process.env.VELA_HOME ?? path.join(os.homedir(), '.vela'));
  if (command === 'mcp') {
    const {serveMcp} = await import('./mcp.js');
    await serveMcp(root);
    return;
  }

  const connection = await connectWorkspace(root);
  const service = {call: connection.call};
  try {
    if (command === 'doctor') { print(await service.call('doctor')); return; }
    if (command === 'profiles') { print(await service.call('profile.list')); return; }
    if (command === 'plan') {
      if (!values.file) throw new Error('plan requires --file REQUEST.json');
      const value = parseExactJSON(await readFile(path.resolve(values.file), 'utf8')) as {project?: unknown; request?: any; sourcePaths?: unknown};
      if (!value.request) throw new Error('Plan file requires request');
      const sourcePaths = Array.isArray(value.sourcePaths) ? value.sourcePaths : [];
      const sourceIds: string[] = [...(value.request.sourceIds ?? [])];
      for (const sourcePath of sourcePaths) {
        if (typeof sourcePath !== 'string') throw new Error('sourcePaths must contain strings');
        sourceIds.push((await service.call('source.import', {path: sourcePath}) as {sourceId: string}).sourceId);
      }
      print(await service.call('plan.create', {project: value.project, request: {...value.request, sourceIds}}));
      return;
    }
    if (command === 'explore') {
      if (!values.file) throw new Error('explore requires --file EXPLORATION.json');
      const value = parseExactJSON(await readFile(path.resolve(values.file), 'utf8')) as {project?: unknown; exploration?: unknown};
      if (!value.exploration) throw new Error('Exploration file requires exploration');
      if (value.project) await service.call('project.save', value.project);
      print(await service.call('exploration.execute', value.exploration));
      return;
    }
    if (command === 'freeze') {
      if (!values.file) throw new Error('freeze requires --file FREEZE.json');
      print(await service.call('exploration.freeze', parseExactJSON(await readFile(path.resolve(values.file), 'utf8'))));
      return;
    }
    if (command === 'run' || command === 'regress') {
      if (!values.plan || !values.device) throw new Error(`${command} requires --plan and --device`);
      if (command === 'regress' && !values.baseline) throw new Error('regress requires --baseline REPORT_ID');
      const report: any = await service.call(command === 'run' ? 'run.execute' : 'regress.execute', {
        planId: values.plan,
        deviceId: values.device,
        caseIds: values.cases?.split(',').map(value => value.trim()).filter(Boolean),
        scenarioId: values.scenario,
        captureNetwork: values.network,
        captureVideo: values.video === true,
        restartApp: values.restart !== false,
        baselineReportId: values.baseline,
      });
      print(report);
      process.exitCode = report.verdict === 'passed' ? 0 : report.verdict === 'failed' ? 1 : 2;
      return;
    }
    if (command === 'report') {
      const reportId = positionals[1];
      if (!reportId) throw new Error('report requires REPORT_ID');
      print(await service.call('report.get', {id: reportId}));
      return;
    }
    if (command === 'debug') {
      const mode = positionals[1] ?? 'devices';
      if (mode === 'devices') { print(await service.call('devices')); return; }
      if (!values.device || !values['app-id']) throw new Error(`debug ${mode} requires --device and --app-id`);
      const started: any = await service.call('debug.start', {deviceId: values.device, appId: values['app-id'], restartApp: values.restart === true});
      try {
        if (mode === 'observe') { print(started); return; }
        if (mode !== 'run' || !values.file) throw new Error('debug run requires --file ACTIONS.json');
        const raw = parseExactJSON(await readFile(path.resolve(values.file), 'utf8'));
        if (!Array.isArray(raw)) throw new Error('Debug action file must contain an array');
        let observation = started.observation;
        const receipts: unknown[] = [];
        for (const item of raw) {
          if (!item || typeof item !== 'object' || Array.isArray(item)) throw new Error('Each debug action must be an object');
          const action = {...item} as Record<string, unknown>;
          if (action.type !== 'wait' && action.type !== 'observe' && action.observationId === undefined) action.observationId = observation.id;
          const result: any = action.type === 'observe'
            ? await service.call('debug.observe', {sessionId: started.sessionId, screenshot: true, tree: true})
            : await service.call('debug.act', {sessionId: started.sessionId, action});
          observation = result.observation;
          receipts.push({action, observationId: observation.id, appId: observation.appId});
        }
        print({sessionId: started.sessionId, receipts, observation});
      } finally { await service.call('debug.close', {sessionId: started.sessionId}); }
      return;
    }
    throw new Error(`Unknown command ${command}\n\n${help}`);
  } finally { await connection.close(); }
}
