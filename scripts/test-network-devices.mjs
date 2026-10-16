import {acceptanceTargets,assertReadyTargets,iosProxyHost} from './acceptance-targets.mjs';
import assert from 'node:assert/strict';
import {mkdtemp,mkdir,writeFile,readFile,readdir,rm} from 'node:fs/promises';
import {execFile as callback} from 'node:child_process';
import {randomBytes} from 'node:crypto';
import os from 'node:os';
import {createServer} from 'node:net';
import {parseArgs,promisify} from 'node:util';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {Service} from '../dist/service.js';
import {Store} from '../dist/store.js';
import {createScenario,RuleSchema,runConfig} from '@vilox/wright';
const root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..'),{values}=parseArgs({options:{target:{type:'string',multiple:true},kind:{type:'string'},output:{type:'string'},'ios-proxy-host':{type:'string'}}});
const targets=acceptanceTargets(values);
const iosHost=iosProxyHost(values,targets),exec=promisify(callback);
const parent=path.resolve(values.output??'output/network-devices');await mkdir(parent,{recursive:true});const output=await mkdtemp(path.join(parent,'run-')),tests=path.join(output,'tests');await mkdir(tests);
const service=new Service(new Store(path.join(output,'workspace'))),routes={},configured=[];await service.init();
const tokenEnv='VILOX_ACCEPTANCE_PROXY_'+randomBytes(8).toString('hex').toUpperCase();let stagedIos;
async function iosCacheFiles(target){
 const directory=await mkdtemp(path.join(os.tmpdir(),'vilox-demo-cache-')),file=path.join(directory,'files.json');
 try{
  await exec('xcrun',['devicectl','device','info','files','--device',target.id,'--domain-type','appDataContainer','--domain-identifier','dev.vilox.demo','--subdirectory','Library/Caches','--no-recurse','--json-output',file],{timeout:30000});
  const data=JSON.parse(await readFile(file,'utf8'));assert.ok(Array.isArray(data.result?.files),'CoreDevice must enumerate the Demo cache');return data.result.files;
 }finally{await rm(directory,{recursive:true,force:true});}
}
async function stageIosCredential(target,address,token){
 assert.equal((await iosCacheFiles(target)).some(file=>file.name==='vilox-proxy-auth.json'),false,'Preserve an existing Demo proxy configuration; finish its previous acceptance cleanup first');
 const directory=await mkdtemp(path.join(os.tmpdir(),'vilox-demo-proxy-')),file=path.join(directory,'vilox-proxy-auth.json');
 try{
  await writeFile(file,JSON.stringify({address,token,expiresAt:Date.now()/1000+600}),{mode:0o600});stagedIos=target;
  await exec('xcrun',['devicectl','device','copy','to','--device',target.id,'--domain-type','appDataContainer','--domain-identifier','dev.vilox.demo','--source',file,'--destination','Library/Caches/vilox-proxy-auth.json'],{timeout:30000});
 }finally{await rm(directory,{recursive:true,force:true});}
}
async function assertCredentialWithheld(directory,token){
 const needles=[Buffer.from(token),Buffer.from('vilox:'+token).toString('base64')].map(value=>Buffer.from(value));
 for(const entry of await readdir(directory,{withFileTypes:true})){
  const file=path.join(directory,entry.name);
  if(entry.isDirectory())await assertCredentialWithheld(file,token);
  else if(entry.isFile()){const data=await readFile(file);assert.ok(needles.every(needle=>!data.includes(needle)),'Proxy credential must not appear in acceptance evidence');}
 }
}
try{
 assertReadyTargets(await service.call('devices'),targets);
 for(const target of targets){
  const host=target.platform==='ios'?iosHost:'127.0.0.1',authenticated=target.platform==='ios'&&target.kind==='physical';
  const server=createServer();await new Promise((resolve,reject)=>{server.once('error',reject);server.listen(0,host,resolve);});const port=server.address().port;await new Promise(resolve=>server.close(resolve));
  const project={id:'network-'+target.platform,name:'Network '+target.platform,platform:target.platform,appId:'dev.vilox.demo',networkRoute:{mode:'app-proxy',host,port,...(authenticated?{tokenEnv}:{}),...(target.platform==='ios'?{}:{devicePort:port})}};
  await service.call('project.save',project);
  const scenario=createScenario(project.id,'Owned proxy response',[RuleSchema.parse({id:'contract',host:'vilox.invalid',path:'/contract',method:'GET',mode:'replace',body:{message:'Vilox network'},headers:{'Content-Type':'application/json'}})],[],['network-contract'],['vilox.invalid']);
  await service.call('scenario.save',scenario);routes[target.id]=host+':'+port;
  if(authenticated){const token=randomBytes(32).toString('hex');process.env[tokenEnv]=token;await stageIosCredential(target,routes[target.id],token);}
  configured.push({name:target.platform,project,device:{id:target.id,kind:target.kind},restartApp:true,captureNetwork:true,scenarioId:scenario.id});
 }
 await writeFile(path.join(tests,'network.vilox.mjs'),`import {test,expect} from '@vilox/wright';
test('UI response and real captured protocol agree',{id:'network-contract'},async({screen,device,vars,network})=>{
 const address=JSON.parse(vars.routes)[(await device.observe()).deviceId];
 const proxy=screen.getByTestId('vilox-proxy');await proxy.scrollIntoViewIfNeeded({timeoutMs:30000});await proxy.fill(address);await device.press('Enter');
 const send=screen.getByTestId('vilox-network-send');await send.scrollIntoViewIfNeeded({timeoutMs:30000});await send.tap();
 await expect(screen.getByTestId('vilox-network-result')).toHaveText('Network: Vilox network',{timeoutMs:15000});
 await network.expectMock('contract');await network.expectResponse('vilox.invalid/contract','/message','Vilox network');await network.expectCount('vilox.invalid/contract',1);
});\n`);
 const config=path.join(output,'vilox.config.mjs');await writeFile(config,'export default '+JSON.stringify({testDir:tests,workers:3,targets:configured,variables:{routes:JSON.stringify(routes)},reporters:['json','junit'],outputDir:path.join(output,'results')})+';\n');
 const result=await runConfig(service,config);await writeFile(path.join(output,'network.json'),JSON.stringify(result,null,2));console.log(result.text);assert.equal(result.report.status,'passed');
 const state=await service.call('workspace.state');assert.equal(state.pendingCleanup.length,0);assert.equal(state.pendingRecovery.devices.length,0);assert.equal(state.pendingRecovery.proxies.length,0);console.log(JSON.stringify({status:'passed',output}));
}finally{
 try{await service.close();service.store.close();}
 finally{
  const token=process.env[tokenEnv];delete process.env[tokenEnv];
  if(stagedIos){
   if((await iosCacheFiles(stagedIos)).some(file=>file.name==='vilox-proxy-auth.json'))await exec('xcrun',['devicectl','device','process','launch','--device',stagedIos.id,'--terminate-existing','dev.vilox.demo'],{timeout:30000});
   assert.equal((await iosCacheFiles(stagedIos)).some(file=>file.name==='vilox-proxy-auth.json'),false,'The Demo must consume its one-shot proxy credential');
   if(token)await assertCredentialWithheld(output,token);
   await writeFile(path.join(output,'proxy-cleanup.json'),JSON.stringify({deviceId:stagedIos.id,oneShotCredentialRemoved:true,credentialRecorded:false},null,2));
  }
 }
}
