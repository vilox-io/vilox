import test from 'node:test';
import assert from 'node:assert/strict';
import {buildAcceptanceCapsule} from '../acceptance-capsule.js';
import {replayProfileFromTrace,digest} from '@vilox/wright';

const now=new Date().toISOString(),device={id:'capsule-device',platform:'android',kind:'simulator',name:'Capsule emulator',status:'device'};
const attempt={id:'attempt_capsule',specId:'spec_capsule',projectId:'project_capsule',planId:'plan_capsule',device,status:'completed',verdict:'passed',results:[],evidenceBundleId:'evidence_capsule',startedAt:now,endedAt:now,cleanup:{status:'complete',updatedAt:now}};
const evidence={id:'evidence_capsule',attemptId:'attempt_capsule',observationIds:['obs_capsule'],screenshots:{},actionEventIds:[],networkFlowIds:[],artifacts:[],completeness:{device:true,screenshots:false,network:'not_requested',video:'not_requested'},warnings:[],createdAt:now};
const report={id:'report_capsule',attemptId:'attempt_capsule',projectId:'project_capsule',planId:'plan_capsule',verdict:'passed',caseResults:[],evidenceBundleId:'evidence_capsule',summary:{total:0,passed:0,failed:0,blocked:0,inconclusive:0},acceptance:{purpose:'capture',status:'not_business',requirements:[]},createdAt:now};
test('acceptance capsule preserves evidence purpose and blocks unverified readiness',()=>{
 const capsule=buildAcceptanceCapsule({report,attempt,evidence,rows:[{data:{health:{status:'healthy'}}}]});
 assert.equal(capsule.schema,'vilox-acceptance-capsule-v1');assert.equal(capsule.readiness,'blocked');assert.ok(capsule.blockers.includes('execution_receipt_missing'));assert.equal(capsule.acceptance.status,'not_business');
});
test('acceptance capsule projects rich device inventory into its declared summary before hashing',()=>{
 const rich={...attempt,device:{...device,model:'Pixel 6',osVersion:'13',transportId:'emulator-5560'}};
 const capsule=buildAcceptanceCapsule({report,attempt:rich,evidence});
 assert.deepEqual(capsule.device,device);assert.equal(rich.device.model,'Pixel 6');
 const {capsuleHash,...content}=capsule;assert.equal(capsuleHash,digest(content));
});
test('replay profile binds its hash to a complete Agent trace',()=>{
 const trace:any={id:'trace_capsule',projectId:'project_capsule',caseId:'case_capsule',stepId:'step_capsule',goal:'Tap Submit',constraints:[],environmentHash:'a'.repeat(64),startFingerprint:'b'.repeat(64),actions:[],complete:true,checkpoints:[],createdAt:now,updatedAt:now};
 const profile=replayProfileFromTrace(trace,{projectId:'project_capsule',project:{appId:'dev.example',platform:'android'}} as any);
 assert.equal(profile.sourceTraceId,'trace_capsule');assert.equal(profile.appId,'dev.example');assert.match(profile.profileHash,/^[a-f0-9]{64}$/);
});
