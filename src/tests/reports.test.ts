import test from 'node:test';import assert from 'node:assert/strict';
import {mkdtemp} from 'node:fs/promises';import os from 'node:os';import path from 'node:path';
import {Store} from '../store.js';import {compactReport} from '../reports.js';

test('compact report preserves failure and evidence links without retransmitting UI trees',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-report-')));await store.init();
 await store.put('runs','r',{id:'r',verdict:'failed',results:[{checks:[{verdict:'failed',evidenceIds:['o']}]}]});
 await store.event('r','observation',{id:'o',screenshot:'runs/r/o.png',tree:'runs/r/o.xml',elements:[{text:'private screen data'}]});
 await store.event('r','app_launched',{appId:'app.test',coldStart:true});
 await store.event('r','action_rejected',{dispatched:false,error:'target changed'});
 const result=await compactReport(store,'r');assert.equal(result.run.verdict,'failed');assert.equal(result.observations[0]!.screenshot,'runs/r/o.png');assert.equal(JSON.stringify(result).includes('private screen data'),false);
 assert.ok(result.events.some(e=>e.type==='app_launched'));assert.ok(result.events.some(e=>e.type==='action_rejected'));
});
