import test from 'node:test';
import assert from 'node:assert/strict';
import {compileDeviceCommand,commandResult,commandError} from '../../packages/device/dist/command.js';

test('CLI validates before runtime startup and rejects ignored flags, missing targets and unsafe ambiguity',async()=>{
 for(const args of [['fill','--session-id','s','--text','x'],['click','--session-id','s'],['list','--device','phone'],['click','--session-id','s','--selector','{"text":"a"}','--text','b'],['back','--session-id','s','--state','visible'],['swipe','--session-id','s','--direction','up','--distance','2'],['open','--device','d','--app','a','--timeout','NaN']])await assert.rejects(compileDeviceCommand(args));
});
test('direct scoped fill compiles to shared bounded execution and preserves empty strings',async()=>{
 const command=await compileDeviceCommand(['fill','--session-id','s','--id','field','--within','{"description":"卡片1"}','--value','','--request','once','--expect','{"text":"完成"}']);
 assert.equal(command.method,'batch');assert.equal(command.params?.requestId,'once');
 assert.deepEqual(command.params?.input.steps[0],{kind:'fill',selector:{resourceId:'field',within:{description:'卡片1'}},text:'',timeoutMs:15000});
 assert.equal(command.params?.input.steps[1].kind,'wait');assert.equal(command.params?.input.steps[1].condition.selector.text,'完成');
});
test('CLI human commands preserve explicit waits, launch policy and bounded swipe geometry',async()=>{
 const clear=await compileDeviceCommand(['clear','--session-id','s','--class','android.widget.EditText']);assert.equal(clear.params?.input.steps[0].text,'');
 const swipe=await compileDeviceCommand(['swipe','--session-id','s','--direction','up']);assert.equal(swipe.params?.input.steps[0].fromY,.75);assert.equal(swipe.params?.input.steps[0].toY,.25);
 const open=await compileDeviceCommand(['open','--device','phone','--app','tv.danmaku.bili','--timeout','2500']);assert.equal(open.params?.startupTimeoutMs,2500);assert.equal(open.params?.launch,'reuse');
 const harmony=await compileDeviceCommand(['open','--device','harmony-sim','--app','dev.vela.demo']);assert.equal(harmony.params?.appId,'dev.vela.demo');
 await assert.rejects(compileDeviceCommand(['open','--device','harmony-sim','--app','dev.vela.demo','--harmony-control','unknown']));
 await assert.rejects(compileDeviceCommand(['open','--device','harmony-sim','--app','dev.vela.demo','--harmony-control','testkit']));
 const wait=await compileDeviceCommand(['wait','--session-id','s','--text','完成','--timeout','700']);assert.equal(wait.params?.input.timeoutMs,700);
});
test('structured CLI results distinguish unknown mutations from rejection and completion',async()=>{
 const cmd=await compileDeviceCommand(['back','--session-id','s','--request','once']);
 for(const [status,exitCode] of [['completed',0],['rejected',2],['unknown',3]] as const){const result=commandResult(cmd,{status,sessionId:'s'});assert.equal(result.exitCode,exitCode);assert.equal(result.output.requestId,'once');assert.equal(result.output.status,status);}
 assert.equal(commandError('click',{code:'TRANSPORT_CLOSED',message:'lost'},true).exitCode,3);
});

test('deep link command uses the shared scoped batch contract and rejects non-URLs',async()=>{const c=await compileDeviceCommand(['open-url','--session-id','s','--url','bilibili://search']);assert.equal(c.params?.input.steps[0].kind,'open_url');await assert.rejects(compileDeviceCommand(['open-url','--session-id','s','--url','not a URL']));});
