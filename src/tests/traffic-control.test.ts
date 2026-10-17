import test from 'node:test';
import assert from 'node:assert/strict';
import {draftRuleFromFlow,dryRunTrafficDraft,importHassanDrafts} from '../traffic.js';
import {buildCaptureWorkspace} from '../capture-workspace.js';

const flow:any={id:'a'.repeat(24),scenarioId:'scene',method:'POST',url:'https://api.example.test/v1/items',startedAt:new Date().toISOString(),endedAt:new Date().toISOString(),status:200,requestJson:{id:1},responseJson:{ok:true},requestComplete:true,complete:true};
test('flow draft is explicit, loss-aware and dry-runnable before activation',()=>{const draft=draftRuleFromFlow(flow,'project','run');assert.equal(draft.status,'draft');assert.equal(draft.schemaStatus,'unverified');const dry=dryRunTrafficDraft(draft);assert.equal(dry.status,'passed');});
test('Hassan imports become loss-aware drafts and unsupported semantics stay rejected',()=>{const result=importHassanDrafts([{id:'simple',host:'api.example.test',path:'/v1/items',method:'POST',protocol:'json',mapped_response_object:{ok:true},mapped_response_status:200},{id:'lossy',host:'api.example.test',path:'/v1/items',advanced_mode:true}],'project');assert.equal(result[0]!.status,'draft');assert.equal(result[1]!.status,'rejected');assert.ok(result[1]!.losses.length>0);});
test('capture workspace exposes CA and owner facts without inventing trust or flow evidence',()=>{const workspace=buildCaptureWorkspace({state:'ready',reachable:true,daemonId:'proxy_1',ownerPid:12,workerId:'network_1',workerPid:13,proxy:'127.0.0.1:8899',caFingerprint256:'AA:BB',selection:{id:'scene',rules:1},cleanupConfirmed:true});assert.equal(workspace.ca.fingerprint256,'AA:BB');assert.equal(workspace.ca.trusted,'unknown');assert.equal(workspace.ca.flowObserved,false);assert.match(workspace.workspaceHash,/^[a-f0-9]{64}$/);});
