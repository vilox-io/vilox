import assert from 'node:assert/strict';
import {mkdtemp,mkdir,writeFile} from 'node:fs/promises';
import {createServer} from 'node:net';
import {parseArgs} from 'node:util';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {Service} from '../dist/service.js';
import {Store} from '../dist/store.js';
import {createScenario,RuleSchema,runConfig} from '@vela/wright';
const root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..'),{values}=parseArgs({options:{target:{type:'string',multiple:true},output:{type:'string'}}});
const targets=(values.target??[]).map(v=>({platform:v.slice(0,v.indexOf('=')),id:v.slice(v.indexOf('=')+1)}));assert.deepEqual(targets.map(t=>t.platform).sort(),['android','harmony','ios']);
const parent=path.resolve(values.output??'output/network-devices');await mkdir(parent,{recursive:true});const output=await mkdtemp(path.join(parent,'run-')),tests=path.join(output,'tests');await mkdir(tests);
const service=new Service(new Store(path.join(output,'workspace'))),routes={},configured=[];await service.init();
try{
 for(const target of targets){
  const server=createServer();await new Promise(resolve=>server.listen(0,'127.0.0.1',resolve));const port=server.address().port;await new Promise(resolve=>server.close(resolve));
  const project={id:'network-'+target.platform,name:'Network '+target.platform,platform:target.platform,appId:'dev.vela.demo',networkRoute:{mode:'app-proxy',host:'127.0.0.1',port,...(target.platform==='ios'?{}:{devicePort:port})}};
  await service.call('project.save',project);
  const scenario=createScenario(project.id,'Owned proxy response',[RuleSchema.parse({id:'contract',host:'vela.invalid',path:'/contract',method:'GET',mode:'replace',body:{message:'Vela network'},headers:{'Content-Type':'application/json'}})],[],['network-contract'],['vela.invalid']);
  await service.call('scenario.save',scenario);routes[target.id]='127.0.0.1:'+port;
  configured.push({name:target.platform,project,device:{id:target.id,kind:'simulator'},captureNetwork:true,scenarioId:scenario.id});
 }
 await writeFile(path.join(tests,'network.vela.mjs'),`import {test,expect} from '@vela/wright';
test('UI response and real captured protocol agree',{id:'network-contract'},async({screen,device,vars,network})=>{
 const address=JSON.parse(vars.routes)[(await device.observe()).deviceId];
 const proxy=screen.getByTestId('vela-proxy');await proxy.scrollIntoViewIfNeeded({timeoutMs:30000});await proxy.fill(address);await device.press('Enter');
 const send=screen.getByTestId('vela-network-send');await send.scrollIntoViewIfNeeded({timeoutMs:30000});await send.tap();
 await expect(screen.getByTestId('vela-network-result')).toHaveText('Network: Vela network',{timeoutMs:15000});
 await network.expectMock('contract');await network.expectResponse('vela.invalid/contract','/message','Vela network');await network.expectCount('vela.invalid/contract',1);
});\n`);
 const config=path.join(output,'vela.config.mjs');await writeFile(config,'export default '+JSON.stringify({testDir:tests,workers:3,targets:configured,variables:{routes:JSON.stringify(routes)},reporters:['json','junit'],outputDir:path.join(output,'results')})+';\n');
 const result=await runConfig(service,config);await writeFile(path.join(output,'network.json'),JSON.stringify(result,null,2));console.log(result.text);assert.equal(result.report.status,'passed');
 const state=await service.call('workspace.state');assert.equal(state.pendingCleanup.length,0);assert.equal(state.pendingRecovery.devices.length,0);console.log(JSON.stringify({status:'passed',output}));
}finally{await service.close();}
