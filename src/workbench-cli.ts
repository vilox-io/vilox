import {parseArgs} from 'node:util';
import {readFile,writeFile} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {applicationOperations,parseApplicationCommand} from '@vela/device/integration';
import {collectFromConfig,parseExactJSON,runConfig,RunSelectionSchema,evaluateSuite} from '@vela/wright';
import {connectWorkspace} from './workspace-connection.js';
import {productVersion} from './version.js';

const help = `Vela — intelligent mobile testing

Commands:
  vela --version
  vela host --token-env NAME [--home PATH] [--port N]
       [--bind ADDRESS --public-url HTTPS_URL --tls-key FILE --tls-cert FILE]
  Remote commands: --host URL --token-env NAME (config and App paths belong to the host)
  vela test [--config vela.config.ts] [--grep TEXT] [--tag TAG] [--shard INDEX/TOTAL] [--var NAME=VALUE]
  vela list [--config vela.config.ts]
  vela device execute --file OPERATION.json
  vela device capabilities [--device DEVICE_ID]
${applicationOperations.map(operation=>`  vela device ${operation.cli}${operation.argument?' '+operation.argument.toUpperCase():''} --device DEVICE_ID`).join('\n')}
  vela status [--home PATH]
  vela project [PROJECT_ID] [--file PROJECT.json]
  vela suites [SUITE_ID]
  vela recording [RECORDING_ID] [--output NEW_TEST.vela.ts]
  vela recording run RECORDING_ID --device DEVICE_ID --file PROJECT.json
  vela doctor [--home PATH]
  vela setup ios --device UDID --team TEAM_ID [--bundle-id ID] [--provision]
  vela setup ios --simulator --output NEW_DIRECTORY
  vela setup harmony --prepare --output NEW_DIRECTORY [--bundle-id ID]
  vela setup harmony --signing-project EXISTING_PROJECT --output NEW_DIRECTORY [--bundle-id ID]
  vela profiles [--home PATH]
  vela plan --file REQUEST.json [--home PATH]
  vela explore --file EXPLORATION.json [--home PATH]
  vela freeze --file FREEZE.json [--home PATH]
  vela run --plan PLAN_ID --device DEVICE_ID [--cases A,B] [--scenario ID] [--network] [--video]
  Run budgets: --case-timeout-ms N --case-max-actions N --suite-timeout-ms N
               --allocation-timeout-ms N --setup-timeout-ms N --cleanup-timeout-ms N
  vela regress --plan PLAN_ID --device DEVICE_ID --baseline REPORT_ID [run options]
  vela cleanup CLEANUP_ID
  vela cancel OPERATION_ID
  vela report REPORT_ID [--trace] [--output NEW_DIRECTORY]
  vela verify-report DIRECTORY
  vela evaluate --file SUITE_REPORT.json --expectations BENCHMARK.json [--home PATH]
  vela inspect --device DEVICE_ID --app-id APP_ID [--restart]
  vela codegen --device DEVICE_ID --app-id APP_ID --file COMMANDS.json [--output TEST.vela.ts] [--title TITLE] [--restart]
  vela debug devices
  vela debug observe --device DEVICE_ID --app-id APP_ID [--restart] [--complete-tree] [--tree-only]
  vela debug run --device DEVICE_ID --app-id APP_ID --file ACTIONS.json [--restart] [--complete-tree] [--tree-only]
  vela mcp [--home PATH]

REQUEST.json contains {project?, request, sourcePaths?}. EXPLORATION.json contains {project?, exploration}.
FREEZE.json contains {explorationId,title,checks,sourceIds?}. Codegen commands use semantic
elementId actions and explicit expectations. Debug actions are device Action objects;
the current observationId is inserted when the field is omitted.`;

const print = (value: unknown) => console.log(JSON.stringify(value, null, 2));
const cleanupFailure=(primary:{error:unknown}|undefined,cleanup:unknown,scope:string)=>primary?new AggregateError([primary.error,cleanup],`${scope} failed: ${primary.error instanceof Error?primary.error.message:String(primary.error)}; cleanup failed: ${cleanup instanceof Error?cleanup.message:String(cleanup)}`):cleanup;

export async function main(argv: string[]) {
  const {values, positionals} = parseArgs({
    args: argv,
    allowPositionals: true,
    options: {
      home: {type: 'string'},
      host:{type:'string'},'token-env':{type:'string'},bind:{type:'string'},port:{type:'string'},
      'public-url':{type:'string'},'tls-key':{type:'string'},'tls-cert':{type:'string'},
      file: {type: 'string'},
      output:{type:'string'},
      title:{type:'string'},
      config: {type:'string'},
      grep: {type:'string'},
      tag: {type:'string',multiple:true},
      shard: {type:'string'},
      var: {type:'string',multiple:true},
      plan: {type: 'string'},
      device: {type: 'string'},
      team: {type: 'string'},
      'bundle-id': {type: 'string'},
      'signing-project': {type: 'string'},
      provision: {type: 'boolean'},
      prepare: {type: 'boolean'},
      simulator: {type: 'boolean'},
      'agent-cache':{type:'string'},
      'case-timeout-ms':{type:'string'},'suite-timeout-ms':{type:'string'},'allocation-timeout-ms':{type:'string'},'setup-timeout-ms':{type:'string'},'cleanup-timeout-ms':{type:'string'},'case-max-actions':{type:'string'},
      trace:{type:'boolean'},
      expectations:{type:'string'},
      cases: {type: 'string'},
      scenario: {type: 'string'},
      baseline: {type: 'string'},
      network: {type: 'boolean'},
      video: {type: 'boolean'},
      restart: {type: 'boolean'},
      'complete-tree': {type: 'boolean'},
      'tree-only': {type: 'boolean'},
      'app-id': {type: 'string'},
      help: {type: 'boolean'},
      version:{type:'boolean'},
    },
  });
  const command = positionals[0] ?? 'help';
  if(values.version){console.log(productVersion);return;}
  if (command === 'help' || values.help) { console.log(help); return; }
  if(command==='setup'){
    const {setupIos,setupHarmony}=await import('./device-setup.js');
    if(positionals[1]==='ios'){
      if(values.prepare||values['signing-project'])throw Error('iOS setup does not accept Harmony signing options');
      await setupIos({device:values.device,team:values.team,bundleId:values['bundle-id'],provision:values.provision,simulator:values.simulator,output:values.output});
    }else if(positionals[1]==='harmony'){
      if(values.device||values.team||values.provision||values.simulator)throw Error('Harmony setup does not accept iOS signing options');
      await setupHarmony({signingProject:values['signing-project'],bundleId:values['bundle-id'],output:values.output,prepare:values.prepare});
    }
    else throw Error('setup requires ios or harmony');
    return;
  }
  const root = path.resolve(values.home ?? process.env.VELA_HOME ?? path.join(os.homedir(), '.vela'));
  const remote=values.host?{url:values.host,tokenEnv:values['token-env']??'VELA_DEVICE_HOST_TOKEN'}:undefined;
  if(command==='host'){
    if(values.host)throw new Error('host starts a DeviceHost; --host selects an existing one');
    const name=values['token-env'];if(!name||!/^[A-Za-z_][A-Za-z0-9_]*$/.test(name))throw new Error('host requires --token-env NAME');
    const token=process.env[name];if(!token)throw new Error('DeviceHost token environment variable is missing');
    if(!!values['tls-key']!==!!values['tls-cert'])throw new Error('Both --tls-key and --tls-cert are required');
    const port=values.port===undefined?0:Number(values.port);if(!Number.isInteger(port)||port<0||port>65535)throw new Error('Invalid DeviceHost port');
    const {startServer}=await import('./server.js');
    const owner=await startServer(root,port,{bind:values.bind,publicUrl:values['public-url'],token,tls:values['tls-key']?{key:values['tls-key'],cert:values['tls-cert']!}:undefined});
    console.log(JSON.stringify({product:'Vela DeviceHost',url:owner.url,tokenEnv:name}));
    await new Promise<void>((resolve,reject)=>{
      const shutdown=()=>{process.off('SIGINT',shutdown);process.off('SIGTERM',shutdown);void owner.close().then(resolve,reject);};
      process.once('SIGINT',shutdown);process.once('SIGTERM',shutdown);
    });return;
  }
  if (command === 'mcp') {
    const {serveMcp} = await import('./mcp.js');
    await serveMcp(root,remote);
    return;
  }

  const testSelection=()=>{
    const variables=Object.fromEntries((values.var??[]).map(item=>{const index=item.indexOf('=');if(index<1)throw new Error('--var requires NAME=VALUE');return[item.slice(0,index),item.slice(index+1)];}));
    let shard:undefined|{index:number;total:number};if(values.shard){const match=/^(\d+)\/(\d+)$/.exec(values.shard);if(!match)throw new Error('--shard requires INDEX/TOTAL');shard={index:Number(match[1]),total:Number(match[2])};if(shard.index<1||shard.total<1||shard.index>shard.total)throw new Error('Invalid shard');}
    return RunSelectionSchema.parse({grep:values.grep,tags:values.tag,shard,variables,agentCache:values['agent-cache']});
  };
  if(command==='evaluate'){if(!values.file||!values.expectations)throw Error('evaluate requires --file and --expectations');print(evaluateSuite(parseExactJSON(await readFile(values.file,'utf8')),parseExactJSON(await readFile(values.expectations,'utf8'))));return;}
  if(command==='verify-report'){if(!positionals[1])throw Error('verify-report requires a directory');const {verifyReportExport}=await import('./report-export.js');print(await verifyReportExport(positionals[1]));return;}
  if(command==='list'&&!remote){
    const collected=await collectFromConfig(path.resolve(values.config??'vela.config.ts'),testSelection());
    print(collected.definitions.map(({testCase,selection})=>({selection,id:testCase.id,title:testCase.title,tags:testCase.tags,platform:testCase.platform,dependsOn:testCase.dependsOn,source:testCase.source,sourceHash:testCase.codeHash})));
    return;
  }

  const connection = await connectWorkspace(root,remote);
  const service = {call: connection.call};
  let commandFailure:{error:unknown}|undefined;
  try {
    if(command==='list'){print(await connection.call('suite.collect',{config:values.config??'vela.config.ts',selection:testSelection()}));return;}
    if(command==='device'){if(positionals[1]==='capabilities')print(await service.call('device.operations',{deviceId:values.device}));else if(positionals[1]==='execute'){if(!values.file)throw Error('device execute requires --file');print(await service.call('device.execute',parseExactJSON(await readFile(path.resolve(values.file),'utf8'))));}else print(await service.call('device.execute',parseApplicationCommand(positionals[1]??'',positionals[2],values.device,values.restart)));return;}
    if(command==='project'){print(await service.call(values.file?'project.save':positionals[1]?'project.get':'project.list',values.file?parseExactJSON(await readFile(path.resolve(values.file),'utf8')):positionals[1]?{id:positionals[1]}:{}));return;}
    if(command==='suites'){print(await service.call(positionals[1]?'suite.get':'suite.list',positionals[1]?{id:positionals[1]}:{}));return;}
    if(command==='recording'){
      if(positionals[1]==='run'){if(!positionals[2]||!values.device||!values.file)throw Error('recording run requires RECORDING_ID, --device and --file PROJECT.json');const result:any=await service.call('recording.run',{id:positionals[2],deviceId:values.device,project:parseExactJSON(await readFile(path.resolve(values.file),'utf8'))});print(result);process.exitCode=result.report.exitCode;return;}
      const recording:any=await service.call(positionals[1]?'recording.get':'recording.list',positionals[1]?{id:positionals[1]}:{});
      if(values.output){if(!positionals[1])throw Error('recording export requires RECORDING_ID');await writeFile(path.resolve(values.output),recording.generatedCode,{flag:'wx',mode:0o600});print({file:path.resolve(values.output),recordingId:recording.id});}else print(recording);return;
    }
    if(command==='status'){print(await service.call('workspace.state'));return;}
    if (command === 'doctor') { print(await service.call('doctor')); return; }
    if(command==='test'){
      const output=remote?await connection.call<Awaited<ReturnType<typeof runConfig>>>('suite.execute',{config:values.config??'vela.config.ts',selection:testSelection()}):await runConfig(connection,path.resolve(values.config??'vela.config.ts'),testSelection());process.stdout.write(output.text);if(output.written.length)console.log('Reports:',output.written.join(', '));process.exitCode=output.report.exitCode;return;
    }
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
        deviceId: values.device,agentCache:values['agent-cache'],
        ...Object.fromEntries([['case-timeout-ms','caseTimeoutMs'],['suite-timeout-ms','suiteTimeoutMs'],['allocation-timeout-ms','allocationTimeoutMs'],['setup-timeout-ms','setupTimeoutMs'],['cleanup-timeout-ms','cleanupTimeoutMs'],['case-max-actions','caseMaxActions']].flatMap(([flag,key])=>values[flag as keyof typeof values]===undefined?[]:[[key,Number(values[flag as keyof typeof values])]])),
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
    if(command==='cleanup'){if(!positionals[1])throw new Error('cleanup requires CLEANUP_ID');print(await service.call('cleanup.retry',{id:positionals[1]}));return;}
    if(command==='cancel'){if(!positionals[1])throw new Error('cancel requires OPERATION_ID');print(await service.call('operation.cancel',{id:positionals[1]}));return;}
    if (command === 'report') {
      const reportId = positionals[1];
      if (!reportId) throw new Error('report requires REPORT_ID');
      if(remote&&values.output){const {exportRemoteReport}=await import('./report-export.js');print(await exportRemoteReport(connection,reportId,values.output));return;}
      print(await service.call(values.output?'report.export':values.trace?'report.trace':'report.get', {id: reportId,...(values.output?{directory:remote?values.output:path.resolve(values.output)}:{})}));
      return;
    }
    if(command==='inspect'||command==='codegen'){
      if(!values.device||!values['app-id'])throw new Error(`${command} requires --device and --app-id`);
      if(command==='codegen'&&!values.file)throw new Error('codegen requires --file COMMANDS.json');
      const started:any=await service.call('inspector.start',{deviceId:values.device,appId:values['app-id'],restartApp:values.restart===true,title:values.title??'Recorded mobile flow'});
      let closeRequested=false,inspectorFailure:{error:unknown}|undefined;
      try{
        if(command==='inspect'){
          const observation={...started.observation,screenshot:started.observation.screenshot?'captured':undefined,tree:started.observation.tree?'captured':undefined};
          print({...started,observation});
          return;
        }
        const commands=parseExactJSON(await readFile(path.resolve(values.file!),'utf8'));
        if(!Array.isArray(commands))throw new Error('Codegen command file must contain an array');
        let state=started;
        for(const item of commands){state=await service.call('inspector.act',{sessionId:started.sessionId,command:item});if(state.requiresObservation)state=await service.call('inspector.observe',{sessionId:started.sessionId,screenshot:true,tree:true});}
        closeRequested=true;state=await service.call('inspector.close',{sessionId:started.sessionId});
        if(values.output){const destination=path.resolve(values.output);await writeFile(destination,state.generatedCode,{flag:'wx',mode:0o600});print({path:destination,recordedSteps:state.recordedSteps});}
        else process.stdout.write(state.generatedCode);
      }catch(error){inspectorFailure={error};throw error;}
      finally{if(!closeRequested)try{await service.call('inspector.close',{sessionId:started.sessionId});}catch(cleanup){throw cleanupFailure(inspectorFailure,cleanup,'Inspector');}}
      return;
    }
    if (command === 'debug') {
      const mode = positionals[1] ?? 'devices';
      if (mode === 'devices') { print(await service.call('devices')); return; }
      if (!values.device || !values['app-id']) throw new Error(`debug ${mode} requires --device and --app-id`);
      const started: any = await service.call('debug.start', {deviceId: values.device, appId: values['app-id'], restartApp: values.restart === true,screenshot:values['tree-only']!==true});
      try {
        if (mode === 'observe') { print(values['complete-tree'] ? {...started, ...await service.call('debug.observe', {sessionId: started.sessionId, screenshot: values['tree-only']!==true, tree: true, completeTree: true}) as object} : started); return; }
        if (mode !== 'run' || !values.file) throw new Error('debug run requires --file ACTIONS.json');
        const raw = parseExactJSON(await readFile(path.resolve(values.file), 'utf8'));
        if (!Array.isArray(raw)) throw new Error('Debug action file must contain an array');
        let observation = values['complete-tree'] ? (await service.call('debug.observe', {sessionId: started.sessionId, screenshot: values['tree-only']!==true, tree: true, completeTree: true}) as any).observation : started.observation;
        const receipts: unknown[] = [];
        for (const item of raw) {
          if (!item || typeof item !== 'object' || Array.isArray(item)) throw new Error('Each debug action must be an object');
          const action = {...item} as Record<string, unknown>;
          if (action.type !== 'wait' && action.type !== 'observe' && action.observationId === undefined) action.observationId = observation.id;
          const result: any = action.type === 'observe'
            ? await service.call('debug.observe', {sessionId: started.sessionId, screenshot: values['tree-only']!==true, tree: true, completeTree: values['complete-tree'] === true})
            : await service.call('debug.act', {sessionId: started.sessionId, action,screenshot:values['tree-only']!==true});
          observation = result.observation;
          if(result.requiresObservation){const refreshed:any=await service.call('debug.observe',{sessionId:started.sessionId,screenshot:values['tree-only']!==true,tree:true,completeTree:values['complete-tree']===true});observation=refreshed.observation;}
          receipts.push({action, observationId: observation.id, appId: observation.appId});
        }
        print({sessionId: started.sessionId, receipts, observation});
      } finally { await service.call('debug.close', {sessionId: started.sessionId}); }
      return;
    }
    throw new Error(`Unknown command ${command}\n\n${help}`);
  }catch(error){commandFailure={error};throw error;}
  finally {try{await connection.close();}catch(cleanup){throw cleanupFailure(commandFailure,cleanup,'Command');}}
}
