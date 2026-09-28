import {readFileSync} from 'node:fs';
import {test,workerConfiguration} from './fixtures.js';
import {RegressionSuite} from './contract.js';
import {executeCase} from './execute.js';
import type {ExecutionStrategy} from './strategy.js';
const suite=RegressionSuite.parse(JSON.parse(readFileSync(workerConfiguration().suiteFile,'utf8')));
for(const spec of suite.cases)test(`${spec.id}: ${spec.title}`,async({device},testInfo)=>{
 // Let Wright record its deadline result and bounded cancellation before the runner hard stop.
 test.setTimeout(spec.timeoutMs + 5000);
 const factory=workerConfiguration().strategy;
 let strategy:ExecutionStrategy|undefined;
 if(factory){const module=await import(factory.module);if(typeof module[factory.exportName]!=='function')throw Error('Registered strategy factory is missing');strategy=await module[factory.exportName]();if(typeof strategy?.decide!=='function')throw Error('Invalid execution strategy');}
 const result=await executeCase(device,spec,(name,body)=>test.step(name,body),strategy);
 testInfo.annotations.push({type:'vela.verdict',description:result.verdict});
 await testInfo.attach('vela-case-result',{body:JSON.stringify(result),contentType:'application/json'});
 if(result.verdict!=='passed')throw Error(`${result.verdict}: ${result.error??spec.title}`);
});
