import {parseArgs} from 'node:util';
import {mkdir,readFile,writeFile} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {applicationOperations,parseApplicationCommand} from '@vilox/device/integration';
import {collectFromConfig,parseExactJSON,runConfig,RunSelectionSchema,evaluateSuite,admitMock} from '@vilox/wright';
import {connectWorkspace} from './workspace-connection.js';
import {productVersion} from './version.js';
import {workspaceReadRequest} from './workspace-summary.js';
import {DebugScreenTextInputSchema,DebugSnapshotInputSchema} from './screen-text-input.js';
import {DoctorInputSchema} from './diagnostics.js';
import {ConnectionStateInputSchema,ConnectionReconcileInputSchema} from './connection-input.js';

const help = `Vilox — intelligent mobile testing

Commands:
  vilox connection state OWNER_ID
  vilox connection reconcile --file CHANNEL_RECOVERY.json
  vilox --version
  vilox service start | status | stop [--home PATH]
  vilox proxy status | start | stop | evidence [--home PATH]
  vilox proxy configure --file PROXY.json
  vilox proxy scene SCENARIO_ID
  vilox wireless --file WIRELESS.json (platform: android/ios/harmony; discover, pair, connect, forget; transport: usb/network)
  vilox helper status | install --device ID
  vilox service serve [--home PATH] (foreground owner)
  vilox host --token-env NAME [--home PATH] [--port N]
       [--bind ADDRESS --public-url HTTPS_URL --tls-key FILE --tls-cert FILE]
  Remote commands: --host URL --token-env NAME (config and App paths belong to the host)
  vilox test [--config vilox.config.ts] [--grep TEXT] [--tag TAG] [--shard INDEX/TOTAL] [--var NAME=VALUE]
  vilox list [--config vilox.config.ts]
  vilox device execute --file OPERATION.json
  vilox device capabilities [--device DEVICE_ID]
${applicationOperations.map(operation=>`  vilox device ${operation.cli}${operation.argument?' '+operation.argument.toUpperCase():''} --device DEVICE_ID`).join('\n')}
  vilox status [RECORD_ID --collection NAME] [--collection NAME --cursor CURSOR] [--limit N] [--home PATH]
  vilox project [PROJECT_ID] [--file PROJECT.json]
  vilox suites [SUITE_ID]
  vilox recording [RECORDING_ID] [--output NEW_TEST.vilox.ts]
  vilox recording run RECORDING_ID --device DEVICE_ID --file PROJECT.json [--restart]
  vilox doctor [--device ID] [--platform android|ios|harmony] [--timeout MS] [--home PATH]
  vilox network address [--port N] [--interface NAME]
  vilox setup ios --device UDID --team TEAM_ID [--bundle-id ID] [--provision]
  vilox setup ios --simulator --output NEW_DIRECTORY
  vilox setup harmony --prepare --output NEW_DIRECTORY [--bundle-id ID]
  vilox setup harmony --signing-project EXISTING_PROJECT --output NEW_DIRECTORY [--bundle-id ID]
  vilox profiles [--home PATH]
  vilox plan --file REQUEST.json [--home PATH]
  vilox prepare-batch --file PLAN_BATCH.json [--home PATH]
  vilox explore --file EXPLORATION.json [--home PATH]
  vilox exploration-report EXPLORATION_ID [--output DIRECTORY] [--home PATH]
  vilox freeze --file FREEZE.json [--home PATH]
  vilox bind-runtime --file BINDING.json
  vilox replay list | get PROFILE_ID | run PROFILE_ID --plan PLAN_ID --device DEVICE_ID [--case CASE_ID]
  vilox acceptance capsule REPORT_ID
  vilox traffic page RUN_ID [--limit N] [--offset N]
  vilox traffic flow RUN_ID FLOW_ID
  vilox traffic draft RUN_ID FLOW_ID --project PROJECT_ID
  vilox traffic dry-run DRAFT_ID
  vilox traffic activate DRAFT_ID --title TITLE
  vilox run --binding BINDING_ID --plan PLAN_ID --device DEVICE_ID [--cases A,B] [--scenario ID] [--network] [--video]
  vilox admit-mock --file ADMISSION.json (planId, scenarioId, caseIds?, timeoutMs?)
  vilox run-batch --file RUN_BATCH.json [--home PATH]
  vilox batches [BATCH_ID]
  Run budgets: --case-timeout-ms N --case-max-actions N --suite-timeout-ms N
               --allocation-timeout-ms N --setup-timeout-ms N --cleanup-timeout-ms N
  vilox regress --plan PLAN_ID --device DEVICE_ID --baseline REPORT_ID [run options]
  vilox cleanup CLEANUP_ID
  vilox cleanup ios-manual-reboot --file REQUEST.json (operator-confirmed recovery; never reboots the phone)
  vilox cleanup harmony-helper --file REVIEWED_REMOVAL.json (explicit first-party helper uninstall; departed owner only)
  vilox cleanup harmony-helper-reconcile --file ORIGINAL_REMOVAL.json (read native terminal evidence; never repeats uninstall)
  vilox cancel OPERATION_ID
  vilox report REPORT_ID [--trace] [--output NEW_DIRECTORY]
  vilox verify-report DIRECTORY
  vilox evaluate --file SUITE_REPORT.json --expectations BENCHMARK.json [--home PATH]
  vilox inspect --device DEVICE_ID --app-id APP_ID [--restart]
  vilox codegen --device DEVICE_ID --app-id APP_ID --file COMMANDS.json [--output TEST.vilox.ts] [--title TITLE] [--restart]
  vilox debug devices
  vilox debug snapshot --file SNAPSHOT.json (existing session; one fresh observation)
  vilox debug text --file SCREEN_TEXT.json (existing sessionId, explicit config, timeoutMs)
  vilox debug observe --device DEVICE_ID --app-id APP_ID [--attach | --restart] [--complete-tree] [--tree-only]
  vilox debug run --device DEVICE_ID --app-id APP_ID --file ACTIONS.json [--attach | --restart] [--complete-tree] [--tree-only]
  vilox mcp [--home PATH]

REQUEST.json contains {project?, request, sourcePaths?}. EXPLORATION.json contains {project?, exploration}.
FREEZE.json contains {explorationId,title,checks,sourceIds?}. Codegen commands use semantic
elementId actions and explicit expectations. Debug actions are device Action objects;
the current observationId is inserted when the field is omitted. Debug --attach connects
to the exact current native window without launching or activating its App.`;

const print = (value: unknown) => console.log(JSON.stringify(value, null, 2));
const cleanupFailure=(primary:{error:unknown}|undefined,cleanup:unknown,scope:string)=>primary?new AggregateError([primary.error,cleanup],`${scope} failed: ${primary.error instanceof Error?primary.error.message:String(primary.error)}; cleanup failed: ${cleanup instanceof Error?cleanup.message:String(cleanup)}`):cleanup;

export async function main(argv: string[]) {
  const {values, positionals} = parseArgs({
    args: argv,
    allowPositionals: true,
    options: {
      platform:{type:'string'},timeout:{type:'string'},
      home: {type: 'string'},
      host:{type:'string'},'token-env':{type:'string'},bind:{type:'string'},port:{type:'string'},
      'public-url':{type:'string'},'tls-key':{type:'string'},'tls-cert':{type:'string'},
      interface:{type:'string'},
      collection:{type:'string'},cursor:{type:'string'},limit:{type:'string'},
      file: {type: 'string'},
      output:{type:'string'},
      title:{type:'string'},
      config: {type:'string'},
      grep: {type:'string'},
      tag: {type:'string',multiple:true},
      shard: {type:'string'},
      var: {type:'string',multiple:true},
      plan: {type: 'string'}, project: {type:'string'}, binding: {type: 'string'},
      'trace-id': {type: 'string'},
      offset:{type:'string'},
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
      'mock-admission':{type:'string'},
      baseline: {type: 'string'},
      network: {type: 'boolean'},
      video: {type: 'boolean'},
      restart: {type: 'boolean'},
      attach: {type: 'boolean'},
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
  if(values.attach&&(command!=='debug'||!['observe','run'].includes(positionals[1]??'devices')))throw new Error('--attach requires debug observe or debug run');
  if(values.attach&&values.restart)throw new Error('--attach and --restart cannot be combined');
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
  const root = path.resolve(values.home ?? process.env.VILOX_HOME ?? path.join(os.homedir(), '.vilox'));
  const remote=values.host?{url:values.host,tokenEnv:values['token-env']??'VILOX_DEVICE_HOST_TOKEN'}:undefined;
  if(command==='proxy'&&positionals[1]==='serve'){if(remote)throw Error('Proxy daemon is a local independent process');await(await import('./proxy-daemon.js')).serveProxy(root);return;}
  if(command==='service'){
    if(remote)throw Error('service lifecycle commands require a local workspace');
    const {serveWorkspaceOwner,workspaceOwnerStatus,stopWorkspaceOwner,ensureWorkspaceOwner}=await import('./workspace-owner.js');
    if(positionals[1]==='serve'){await serveWorkspaceOwner(root);return;}
    if(positionals[1]==='status'){print(await workspaceOwnerStatus(root));return;}
    if(positionals[1]==='stop'){print(await stopWorkspaceOwner(root));return;}
    if(positionals[1]==='start'){
      const {Store}=await import('./store.js');const store=new Store(root);await store.init();
      try{const running=await ensureWorkspaceOwner(root,store);print({url:running.endpoint.url,buildId:running.info.buildId,owner:running.info.owner});}finally{store.close();}return;
    }
    throw Error('service requires start, status, stop or serve');
  }
  if(command==='host'){
    if(values.host)throw new Error('host starts a DeviceHost; --host selects an existing one');
    const name=values['token-env'];if(!name||!/^[A-Za-z_][A-Za-z0-9_]*$/.test(name))throw new Error('host requires --token-env NAME');
    const token=process.env[name];if(!token)throw new Error('DeviceHost token environment variable is missing');
    if(!!values['tls-key']!==!!values['tls-cert'])throw new Error('Both --tls-key and --tls-cert are required');
    const port=values.port===undefined?0:Number(values.port);if(!Number.isInteger(port)||port<0||port>65535)throw new Error('Invalid DeviceHost port');
    const {startServer}=await import('./server.js');
    const owner=await startServer(root,port,{lifecycle:'host',bind:values.bind,publicUrl:values['public-url'],token,tls:values['tls-key']?{key:values['tls-key'],cert:values['tls-cert']!}:undefined});
    console.log(JSON.stringify({product:'Vilox DeviceHost',url:owner.url,tokenEnv:name}));
    const interrupt=()=>{void owner.close('SIGINT').catch(error=>console.error(String(error)));},terminate=()=>{void owner.close('SIGTERM').catch(error=>console.error(String(error)));};
    process.on('SIGINT',interrupt);process.on('SIGTERM',terminate);
    try{await owner.closed;}finally{process.off('SIGINT',interrupt);process.off('SIGTERM',terminate);}return;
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
    const collected=await collectFromConfig(path.resolve(values.config??'vilox.config.ts'),testSelection());
    print(collected.definitions.map(({testCase,selection})=>({selection,id:testCase.id,title:testCase.title,tags:testCase.tags,platform:testCase.platform,dependsOn:testCase.dependsOn,source:testCase.source,sourceHash:testCase.codeHash})));
    return;
  }

  const connection = await connectWorkspace(root,remote);
  const service = {call: connection.call};
  let commandFailure:{error:unknown}|undefined;
  try {
    if(command==='proxy'){const operation=positionals[1]??'status';if(!['status','workspace','start','stop','install','configure','evidence','setup','scene'].includes(operation))throw Error('Unsupported proxy command');print(await service.call('proxy.'+operation,values.file?parseExactJSON(await readFile(values.file,'utf8')):operation==='scene'?{scenarioId:positionals[2]}:{}));return;}
    if(command==='wireless'){print(await service.call('device.connection',values.file?parseExactJSON(await readFile(values.file,'utf8')):{operation:'discover'}));return;}
    if(command==='helper'){const operation=positionals[1]??'status';if(!['status','install'].includes(operation)||!values.device)throw Error('helper status/install requires --device');print(await service.call('helper.'+operation,{deviceId:values.device}));return;}
    if(command==='list'){print(await connection.call('suite.collect',{config:values.config??'vilox.config.ts',selection:testSelection()}));return;}
    if(command==='network'){
      if(positionals[1]!=='address')throw Error('network requires address');
      print(await service.call('network.addresses',{...(values.port===undefined?{}:{port:Number(values.port)}),interface:values.interface}));return;
    }
    if(command==='replay'){
      const operation=positionals[1]??'list';
      if(operation==='list'){print(await service.call('replay.profile.list',{}));return;}
      const traceId=values['trace-id']??positionals[2];if(!traceId)throw Error('replay get/run requires PROFILE_ID or --trace-id');
      if(operation==='get'){print(await service.call('replay.profile.get',{id:traceId}));return;}
      if(operation==='run'){if(!values.plan||!values.device)throw Error('replay run requires --plan PLAN_ID and --device DEVICE_ID');const caseId=positionals[3]??values.cases?.split(',')[0];if(!caseId)throw Error('replay run requires CASE_ID or --cases CASE_ID');const result:any=await service.call('replay.profile.run',{traceId,planId:values.plan,deviceId:values.device,caseIds:[caseId],captureNetwork:values.network,captureVideo:values.video,restartApp:values.restart});print(result);return;}
      throw Error('replay requires list, get or run');
    }
    if(command==='acceptance'){if(positionals[1]!=='capsule'||!positionals[2])throw Error('acceptance capsule requires REPORT_ID');print(await service.call('acceptance.capsule',{reportId:positionals[2]}));return;}
    if(command==='traffic'){
      const operation=positionals[1],runId=positionals[2];
      if(operation==='page'){if(!runId)throw Error('traffic page requires RUN_ID');print(await service.call('traffic.page',{runId,offset:Number(values.offset??0),limit:Number(values.limit??50)}));return;}
      if(operation==='flow'){if(!runId||!positionals[3])throw Error('traffic flow requires RUN_ID FLOW_ID');print(await service.call('traffic.flow',{runId,flowId:positionals[3]}));return;}
      if(operation==='draft'){if(!runId||!positionals[3]||!values['project'])throw Error('traffic draft requires RUN_ID FLOW_ID --project PROJECT_ID');print(await service.call('traffic.draft',{runId,flowId:positionals[3],projectId:values['project']}));return;}
      if(operation==='dry-run'){if(!runId)throw Error('traffic dry-run requires DRAFT_ID');print(await service.call('traffic.dry-run',{id:runId}));return;}
      if(operation==='activate'){if(!runId||!values.title)throw Error('traffic activate requires DRAFT_ID --title TITLE');print(await service.call('traffic.activate',{id:runId,name:values.title}));return;}
      throw Error('traffic requires page, flow, draft, dry-run or activate');
    }
    if(command==='device'){if(positionals[1]==='capabilities')print(await service.call('device.operations',{deviceId:values.device}));else if(positionals[1]==='execute'){if(!values.file)throw Error('device execute requires --file');print(await service.call('device.execute',parseExactJSON(await readFile(path.resolve(values.file),'utf8'))));}else print(await service.call('device.execute',parseApplicationCommand(positionals[1]??'',positionals[2],values.device,values.restart)));return;}
    if(command==='project'){print(await service.call(values.file?'project.save':positionals[1]?'project.get':'project.list',values.file?parseExactJSON(await readFile(path.resolve(values.file),'utf8')):positionals[1]?{id:positionals[1]}:{}));return;}
    if(command==='suites'){print(await service.call(positionals[1]?'suite.get':'suite.list',positionals[1]?{id:positionals[1]}:{}));return;}
    if(command==='recording'){
      if(positionals[1]==='run'){if(!positionals[2]||!values.device||!values.file)throw Error('recording run requires RECORDING_ID, --device and --file PROJECT.json');const result:any=await service.call('recording.run',{id:positionals[2],deviceId:values.device,project:parseExactJSON(await readFile(path.resolve(values.file),'utf8')),restartApp:values.restart});print(result);process.exitCode=result.report.exitCode;return;}
      const recording:any=await service.call(positionals[1]?'recording.get':'recording.list',positionals[1]?{id:positionals[1]}:{});
      if(values.output){if(!positionals[1])throw Error('recording export requires RECORDING_ID');await writeFile(path.resolve(values.output),recording.generatedCode,{flag:'wx',mode:0o600});print({file:path.resolve(values.output),recordingId:recording.id});}else print(recording);return;
    }
    if(command==='status'){const request=workspaceReadRequest({id:positionals[1],collection:values.collection,cursor:values.cursor,limit:values.limit===undefined?undefined:Number(values.limit)});print(await service.call(request.method,request.input));return;}
    if (command === 'doctor') { print(await service.call('doctor',DoctorInputSchema.parse({deviceId:values.device,platform:values.platform,timeoutMs:values.timeout===undefined?undefined:Number(values.timeout)}))); return; }
    if(command==='test'){
      const output=remote?await connection.call<Awaited<ReturnType<typeof runConfig>>>('suite.execute',{config:values.config??'vilox.config.ts',selection:testSelection()}):await runConfig(connection,path.resolve(values.config??'vilox.config.ts'),testSelection());process.stdout.write(output.text);if(output.written.length)console.log('Reports:',output.written.join(', '));process.exitCode=output.report.exitCode;return;
    }
    if (command === 'profiles') { print(await service.call('profile.list')); return; }
    if(command==='prepare-batch'||command==='run-batch'){
      if(!values.file)throw new Error(`${command} requires --file BATCH.json`);
      const output:any=await service.call(command==='prepare-batch'?'plan.batch':'run.batch',parseExactJSON(await readFile(path.resolve(values.file),'utf8')));
      print(output);if(command==='run-batch')process.exitCode=output.verdict==='passed'?0:output.verdict==='failed'?1:2;return;
    }
    if(command==='bind-runtime'){if(!values.file)throw Error('bind-runtime requires --file');print(await service.call('runtime.bind',parseExactJSON(await readFile(path.resolve(values.file),'utf8'))));return;}
    if(command==='batches'){print(await service.call(positionals[1]?'batch.get':'batch.list',positionals[1]?{id:positionals[1]}:{}));return;}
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
    if(command==='exploration-report'){
      const id=positionals[1];if(!id)throw Error('exploration-report requires EXPLORATION_ID');const report:any=await service.call('exploration.report',{id});
      if(values.output){const directory=path.resolve(values.output);await mkdir(directory,{recursive:true});await writeFile(path.join(directory,'summary.json'),JSON.stringify(report.summary,null,2)+'\n',{flag:'wx'});await writeFile(path.join(directory,'graph.json'),JSON.stringify(report.graph,null,2)+'\n',{flag:'wx'});await writeFile(path.join(directory,'tree.txt'),report.tree,{flag:'wx'});await writeFile(path.join(directory,'failure-review.json'),JSON.stringify(report.failureReview,null,2)+'\n',{flag:'wx'});print({directory,files:['summary.json','graph.json','tree.txt','failure-review.json']});
      }else print(report);return;
    }
    if (command === 'freeze') {
      if (!values.file) throw new Error('freeze requires --file FREEZE.json');
      print(await service.call('exploration.freeze', parseExactJSON(await readFile(path.resolve(values.file), 'utf8'))));
      return;
    }
    if(command==='admit-mock'){
      if(!values.file)throw new Error('admit-mock requires --file ADMISSION.json');
      const result=await admitMock(connection,parseExactJSON(await readFile(path.resolve(values.file),'utf8')) as Parameters<typeof admitMock>[1]);
      print(result);if(result.status!=='admitted')process.exitCode=1;return;
    }
    if (command === 'run' || command === 'regress') {
      if (!values.plan || !values.device) throw new Error(`${command} requires --plan and --device`);
      if (command === 'regress' && !values.baseline) throw new Error('regress requires --baseline REPORT_ID');
      const report: any = await service.call(command === 'run' ? 'run.execute' : 'regress.execute', {
        planId: values.plan,runtimeBindingId:values.binding,
        deviceId: values.device,agentCache:values['agent-cache'],
        ...Object.fromEntries([['case-timeout-ms','caseTimeoutMs'],['suite-timeout-ms','suiteTimeoutMs'],['allocation-timeout-ms','allocationTimeoutMs'],['setup-timeout-ms','setupTimeoutMs'],['cleanup-timeout-ms','cleanupTimeoutMs'],['case-max-actions','caseMaxActions']].flatMap(([flag,key])=>values[flag as keyof typeof values]===undefined?[]:[[key,Number(values[flag as keyof typeof values])]])),
        caseIds: values.cases?.split(',').map(value => value.trim()).filter(Boolean),
        scenarioId: values.scenario,
        mockAdmissionId:values['mock-admission'],
        captureNetwork: values.network,
        captureVideo: values.video === true,
        restartApp: values.restart === true,
        baselineReportId: values.baseline,
      });
      print(report);
      process.exitCode = report.verdict === 'passed' ? 0 : report.verdict === 'failed' ? 1 : 2;
      return;
    }
    if(command==='connection'){
      if(positionals[1]==='state'){print(await service.call('connection.state',ConnectionStateInputSchema.parse({id:positionals[2]})));return;}
      if(positionals[1]!=='reconcile'||!values.file)throw Error('connection requires state OWNER_ID or reconcile --file CHANNEL_RECOVERY.json');
      const input=ConnectionReconcileInputSchema.parse(parseExactJSON(await readFile(path.resolve(values.file),'utf8')));print(await service.call('connection.reconcile',input));return;
    }
    if(command==='cleanup'){if(positionals[1]==='harmony-helper-reconcile'){if(!values.file)throw Error('cleanup harmony-helper-reconcile requires the exact original removal request');print(await service.call('cleanup.harmony.helper.reconcile',parseExactJSON(await readFile(path.resolve(values.file),'utf8'))));return;}if(positionals[1]==='harmony-helper'){if(!values.file)throw Error('cleanup harmony-helper requires an explicit reviewed removal request');print(await service.call('cleanup.harmony.helper',parseExactJSON(await readFile(path.resolve(values.file),'utf8'))));return;}if(positionals[1]==='ios-reboot'){if(!values.file)throw Error('cleanup ios-reboot requires a reviewed --file with exact journal hashes and requestId');print(await service.call('cleanup.ios.reboot',parseExactJSON(await readFile(path.resolve(values.file),'utf8'))));return;}if(positionals[1]==='ios-manual-reboot'){if(!values.file)throw Error('cleanup ios-manual-reboot requires the exact operator-confirmed recovery request');print(await service.call('cleanup.ios.manual-reboot',parseExactJSON(await readFile(path.resolve(values.file),'utf8'))));return;}if(!positionals[1])throw new Error('cleanup requires CLEANUP_ID');print(await service.call('cleanup.retry',{id:positionals[1]}));return;}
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
      if(mode==='snapshot'){
        if(!values.file)throw new Error('debug snapshot requires --file SNAPSHOT.json');
        const input=DebugSnapshotInputSchema.parse(parseExactJSON(await readFile(path.resolve(values.file),'utf8')));
        const value:any=await service.call('debug.snapshot',input);print(value);if(value.snapshot.status!=='captured')process.exitCode=1;return;
      }
      if(mode==='text'){
        if(!values.file)throw new Error('debug text requires --file SCREEN_TEXT.json');
        const input=DebugScreenTextInputSchema.parse(parseExactJSON(await readFile(path.resolve(values.file),'utf8')));
        const value:any=await service.call('debug.screen-text',input);print(value);if(value.result.status!=='completed'||value.conditions&&value.conditions.status!=='matched')process.exitCode=1;return;
      }
      if (!values.device || !values['app-id']) throw new Error(`debug ${mode} requires --device and --app-id`);
      const started: any = await service.call(values.attach?'debug.attach':'debug.start', {deviceId: values.device, appId: values['app-id'], ...(values.attach?{}:{restartApp:values.restart===true}),screenshot:values['tree-only']!==true});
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
            : await service.call('debug.act', {sessionId: started.sessionId, action,screenshot:values['tree-only']!==true,...(values['complete-tree']?{request:{tree:{scope:'app',completeness:'complete'},image:values['tree-only']?'none':'aligned'}}:{})});
          observation = result.observation;
          if(values.attach&&result.requiresObservation){
            receipts.push({action,observationId:observation.id,appId:observation.appId,requiresObservation:true,observationError:result.observationError});
            print({sessionId:started.sessionId,receipts,observation,requiresObservation:true,observationError:result.observationError});
            process.exitCode=2;return;
          }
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
