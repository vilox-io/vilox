import test from 'node:test';import assert from 'node:assert/strict';import {mkdtemp} from 'node:fs/promises';import path from 'node:path';import os from 'node:os';
import {Service} from '../service.js';import {Store} from '../store.js';
test('regression summaries retain counts while case evidence stays behind an explicit read',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-regression-report-'))),service=new Service(store);await service.init();
 try{const report={id:'report-one',projectId:'p',createdAt:'2026-09-27',scope:3,uniqueExecuted:2,latestVerdicts:{passed:1,failed:1,not_executed:1},cases:[{name:'one',verdict:'passed',attempts:[{runId:'evidence'}]}]};await store.put('regression-reports',report.id,report,true);
 const state=await service.state(true);assert.equal(state.regressionReports[0]?.uniqueExecuted,2);assert.equal('cases' in state.regressionReports[0]!,false);assert.deepEqual(await service.call('regression.get',{reportId:report.id}),report);await assert.rejects(service.call('regression.get',{reportId:'../other'}));
 }finally{await service.close();}
});
