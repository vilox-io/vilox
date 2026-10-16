import assert from 'node:assert/strict';
import {mkdtemp,writeFile,mkdir} from 'node:fs/promises';
import {parseArgs,promisify} from 'node:util';
import {execFile} from 'node:child_process';
import {randomBytes} from 'node:crypto';
import {pathToFileURL,fileURLToPath} from 'node:url';
import path from 'node:path';
import {Client} from '@modelcontextprotocol/sdk/client/index.js';
import {StdioClientTransport} from '@modelcontextprotocol/sdk/client/stdio.js';
import {startServer} from '../dist/server.js';
import {connectRemoteWorkspace} from '../dist/remote-workspace.js';
import {runtimeIdentity} from '../dist/runtime-identity.js';

const exec=promisify(execFile),root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const {values}=parseArgs({options:{target:{type:'string',multiple:true},output:{type:'string'}}});
const targets=(values.target??[]).map(value=>{const split=value.indexOf('=');assert.ok(split>0);return{platform:value.slice(0,split),id:value.slice(split+1)};});
assert.ok(targets.length&&targets.every(t=>['android','ios','harmony'].includes(t.platform)&&t.id),'Select current simulators explicitly');
assert.equal(new Set(targets.map(t=>t.platform)).size,targets.length);
if(targets.some(t=>t.platform==='harmony'))assert.equal(process.env.VILOX_HARMONY_WEBVIEW_PORT,'9222','Explicitly select the TCP debug port enabled by this Demo');
const directory=path.resolve(values.output??'output/device-host-acceptance');await mkdir(directory,{recursive:true});
const work=await mkdtemp(path.join(directory,'run-')),token=randomBytes(32).toString('hex'),tokenEnv='VILOX_ACCEPTANCE_DEVICE_HOST_TOKEN',previous=process.env[tokenEnv];process.env[tokenEnv]=token;
let owner,connection,client;
const evidence={work,targets,phases:[]};
const save=()=>writeFile(path.join(work,'acceptance.json'),JSON.stringify(evidence,null,2));
const clean=async()=>{const state=await connection.call('workspace.state');assert.equal(state.activeOperations.length,0);assert.equal(state.pendingCleanup.length,0);assert.equal(state.pendingRecovery.devices.length,0);assert.equal(state.pendingRecovery.proxies.length,0);return state;};
try{
  const urls=new Map();for(const target of targets){
    if(target.platform==='android')urls.set(target.platform,'file:///android_asset/hybrid.html');
    else if(target.platform==='harmony')urls.set(target.platform,'resource://rawfile/hybrid.html');
    else{const {stdout}=await exec('xcrun',['simctl','get_app_container',target.id,'dev.vilox.demo','app']);urls.set(target.platform,pathToFileURL(path.join(stdout.trim(),'hybrid.html')).href);}
  }
  const source=targets.map(target=>{
    const open=target.platform==='android'?"await device.openUrl('vilox-demo://hybrid');":"await screen.getByTestId('vilox-open-webview').tap();";
    const bind=`const page=await screen.webview({url:${JSON.stringify(urls.get(target.platform))}});`;
    return `test('Remote native + DOM ${target.platform}',{platform:${JSON.stringify(target.platform)},tags:['positive']},async({screen,device})=>{
      ${open}${bind}
      await expect(page.locator('button')).toHaveText(['Submit','Unavailable action','Change URL']);
      await expect(page.locator('button').filter({hasText:'Submit'}).first()).toHaveCount(1);
      await page.getByText('Submit').waitFor({state:'visible'});
      await expect(page.getByRole('button',{name:/^Submit$/})).toHaveCount(1);
      await expect(page.getByLabel('Submit')).toHaveCount(0);
      await expect(page.getByRole('textbox',{name:'Name'})).toBeEditable();
      await expect(page.getByText('Unavailable action')).toBeDisabled();
      await expect(page.locator('input').first()).toBeEditable();
      await expect(page.locator('input').last()).toBeDisabled();
      await expect(page.locator('button').nth(99)).toBeHidden({timeoutMs:0});
      await page.locator('button').nth(99).waitFor({state:'detached',timeoutMs:0});
      await expect(page.getByTestId('web-disabled')).not.toBeEnabled();
      await expect(page.getByTestId('web-aria-disabled')).not.toBeEnabled();
      await expect(page.locator('label').filter({hasText:'Name'}).locator('input')).toHaveCount(1);
      await page.getByLabel('Name').fill('Vilox DeviceHost');
      await expect(page.getByTestId('web-name')).toHaveValue('Vilox DeviceHost');
      await expect(page.getByTestId('web-name')).toBeFocused();
      ${target.platform==='android'?"await device.execute({operation:'keyboard.hide'});":""}
      await page.getByRole('button',{name:'Submit'}).click();
      await expect(page.getByTestId('web-result')).toHaveText('Submitted: Vilox DeviceHost');
      const frame=await page.frame('#frame','about:srcdoc');await frame.getByTestId('frame-button').click();await expect(frame.getByTestId('frame-button')).toHaveText('Frame done');
      const shadow=await page.shadow('#shadow');await shadow.getByTestId('shadow-button').click();await expect(shadow.getByTestId('shadow-button')).toHaveText('Shadow done');
    });
    test('Disabled DOM refuses input ${target.platform}',{platform:${JSON.stringify(target.platform)},tags:['disabled']},async({screen,device})=>{
      ${open}${bind}await expect(page.getByTestId('web-disabled')).not.toBeEnabled();
      await page.getByTestId('web-disabled').fill('Must not dispatch',{timeoutMs:0});
    });
    test('Changed DOM document refuses input ${target.platform}',{platform:${JSON.stringify(target.platform)},tags:['stale']},async({screen,device})=>{
      ${open}${bind}await device.execute({operation:'apps.launch',appId:'dev.vilox.demo',restart:true});${open}
      const replacement=await screen.webview({url:${JSON.stringify(urls.get(target.platform))}});
      await expect(replacement.getByTestId('web-name')).toHaveValue('');
      await page.getByTestId('web-name').fill('Must not dispatch',{timeoutMs:8000});
    });`;
  }).join('\n');
  await writeFile(path.join(work,'hybrid.vilox.mjs'),`import {test,expect} from ${JSON.stringify(import.meta.resolve('@vilox/wright'))};\n${source}`);
  const config=path.join(work,'vilox.config.mjs');await writeFile(config,'export default '+JSON.stringify({testDir:'.',workers:targets.length,retries:0,caseTimeoutMs:60000,setupTimeoutMs:60000,reporters:['json'],targets:targets.map(t=>({name:t.platform,device:{id:t.id,kind:'simulator'},project:{id:'host-'+t.platform,name:'DeviceHost '+t.platform,platform:t.platform,appId:'dev.vilox.demo'}}))}));
  owner=await startServer(path.join(work,'workspace'),0,{token});connection=await connectRemoteWorkspace({url:owner.url,tokenEnv});evidence.runtime=await runtimeIdentity();
  const cli=async(...args)=>JSON.parse((await exec(process.execPath,[path.join(root,'dist/cli.js'),...args,'--host',owner.url,'--token-env',tokenEnv],{cwd:root,env:process.env,timeout:120000,maxBuffer:16*1024*1024})).stdout);
  const inventory=await connection.call('devices');for(const target of targets)assert.ok(inventory.some(d=>d.id===target.id&&d.platform===target.platform&&d.kind==='simulator'&&d.status==='device'));
  const collected=await cli('list','--config',config);assert.equal(collected.length,targets.length*3);
  client=new Client({name:'vilox-device-host-acceptance',version:'1.0.0'});
  await client.connect(new StdioClientTransport({command:process.execPath,args:[path.join(root,'dist/cli.js'),'mcp','--host',owner.url,'--token-env',tokenEnv],cwd:root,env:process.env,stderr:'pipe'}));
  const tools=new Map((await client.listTools()).tools.map(tool=>[tool.name,tool]));
  for(const name of ['vilox_devices','vilox_device','vilox_test','vilox_inspect','vilox_screen','vilox_cancel','vilox_cleanup','vilox_report','vilox_export_report'])assert.ok(tools.has(name),'Missing DeviceHost tool: '+name);
  const screen=tools.get('vilox_screen').inputSchema;
  assert.ok(screen.required?.includes('sessionId'));assert.ok(screen.required?.includes('action'));
  assert.equal(screen.properties?.streamId?.type,'string');assert.equal(screen.properties?.afterSequence?.type,'integer');
  const mcp=await client.callTool({name:'vilox_test',arguments:{config,tags:['positive']}},undefined,{timeout:600000});assert.equal(mcp.isError,undefined);
  const result=mcp.structuredContent;await writeFile(path.join(work,'positive.json'),JSON.stringify(result,null,2));
  evidence.phases.push({name:'remote-cli-mcp-native-dom',report:result.report});await save();assert.equal(result.report.status,'passed');
  const exports=[];for(const attempt of result.report.tests.flatMap(t=>t.attempts)){
    const exported=await cli('report',attempt.reportId,'--output',path.join(work,'exports',attempt.reportId));
    const verified=await cli('verify-report',exported.directory);assert.equal(verified.verified,true);exports.push(verified);
  }
  evidence.phases.push({name:'authenticated-report-export',exports});await clean();await save();
  for(const negative of ['disabled','stale']){
    const result=await connection.call('suite.execute',{config,selection:{tags:[negative]}});await writeFile(path.join(work,negative+'.json'),JSON.stringify(result,null,2));
    assert.notEqual(result.report.status,'passed');assert.equal(result.report.tests.length,targets.length);
    for(const attempt of result.report.tests.flatMap(t=>t.attempts)){
      assert.notEqual(attempt.verdict,'passed');assert.equal(attempt.cleanup,'complete');assert.equal(attempt.codeCleanup,'complete');
      const trace=await connection.call('report.trace',{id:attempt.reportId});
      assert.ok(trace.rows.some(row=>row.type==='webview_failed'&&row.data.actionType==='fill'&&row.data.dispatched===false));
      assert.match(attempt.error,negative==='disabled'?/Target not actionable/:/document changed/i);
      assert.equal(trace.rows.some(row=>row.type==='action_unknown'||row.type==='webview_completed'&&row.data.actionType==='fill'),false);
    }
    evidence.phases.push({name:negative+'-input-refusal',summary:result.report.summary,dispatched:false});await clean();await save();
  }
  evidence.state=await clean();evidence.status='passed';
}catch(error){evidence.status='failed';evidence.error=String(error);throw error;}
finally{await client?.close();await connection?.close();await owner?.close();await save();if(previous===undefined)delete process.env[tokenEnv];else process.env[tokenEnv]=previous;console.log(JSON.stringify({work,status:evidence.status,phases:evidence.phases.map(p=>({name:p.name,status:p.report?.status??'verified'}))},null,2));}
