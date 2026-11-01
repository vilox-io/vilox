// Package testworker builds isolated collection/attempt protocol fixtures. It
// does not substitute a device or provide native acceptance evidence.
package testworker

import (
	"os"
	"path/filepath"
	"testing"
)

// Write creates a dependency-free framed-IPC fixture. Bootstrap calls
// emitResult(value); snapshotHash(value) uses the same canonical hash contract
// as the real worker. Each attempt runs bootstrap in a fresh Worker isolate.
func Write(t testing.TB, sdk, bootstrap string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "dist"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string]string{
		"package.json":            `{"name":"@vilox/test","version":"0.1.0","type":"module","dependencies":{}}`,
		"dist/index.js":           sdk,
		"dist/case.js":            "import {emitResult,snapshotHash} from './fixture-ipc.js';\n" + bootstrap,
		"dist/fixture-ipc.js":     fixtureIPC,
		"dist/fixture-attempt.js": fixtureAttempt,
		"dist/runner.js":          fixtureLane,
	} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(root, "dist/runner.js")
}

const fixtureIPC = `import {writeSync,createReadStream} from 'node:fs';
import {isMainThread,parentPort} from 'node:worker_threads';
import {createHash} from 'node:crypto';
export function writeFrame(value){const body=Buffer.from(JSON.stringify(value)),header=Buffer.alloc(4);header.writeUInt32BE(body.length);const frame=Buffer.concat([header,body]);for(let offset=0;offset<frame.length;)offset+=writeSync(4,frame,offset,frame.length-offset)}
export function emitResult(value){if(isMainThread)writeFrame(value);else {parentPort.postMessage({result:value});process.exit(0)}}
export async function* frames(){let buffered=Buffer.alloc(0);for await(const chunk of createReadStream('',{fd:3})){buffered=Buffer.concat([buffered,chunk]);while(buffered.length>=4){const n=buffered.readUInt32BE(0);if(!n||n>64<<20)throw Error('WORKER_INVALID_FRAME');if(buffered.length<4+n)break;yield JSON.parse(buffered.subarray(4,4+n));buffered=buffered.subarray(4+n)}}if(buffered.length)throw Error('WORKER_INVALID_FRAME')}
function canonical(value){if(value===null||typeof value==='boolean')return JSON.stringify(value);if(typeof value==='number'){if(!Number.isFinite(value)||(Number.isInteger(value)&&!Number.isSafeInteger(value)))throw Error('UNSAFE_JSON_INTEGER');return JSON.stringify(value)}if(typeof value==='string'){if(!value.isWellFormed())throw Error('INVALID_JSON_UNICODE');return JSON.stringify(value)}if(Array.isArray(value))return '['+value.map(canonical).join(',')+']';if(value&&typeof value==='object')return '{'+Object.keys(value).sort().map(k=>canonical(k)+':'+canonical(value[k])).join(',')+'}';throw Error('INVALID_CANONICAL_JSON')}
export function snapshotHash(value){const {hash,...contents}=value;return createHash('sha256').update(canonical(contents)).digest('hex')}
`

const fixtureAttempt = `import {parentPort,workerData} from 'node:worker_threads';
process.argv=[process.execPath,new URL('case.js',import.meta.url).pathname,'attempt',workerData.snapshotPath,workerData.testId];
parentPort.on('message',message=>{if(message==='cancel')process.emit('SIGTERM')});
await import('./case.js');
`

const fixtureLane = `import {Worker} from 'node:worker_threads';
import {frames,writeFrame} from './fixture-ipc.js';
if(process.argv[2]!=='lane'){await import('./case.js')}else{
 let active;
 const stop=()=>{if(active){active.worker.postMessage('cancel');active.done.then(()=>process.exit(0))}else process.exit(0)};
 process.on('SIGTERM',stop);process.on('SIGINT',stop);
 for await(const frame of frames()){
  if(frame.type==='cancel'){if(!active||active.attemptId!==frame.attemptId)throw Error('WORKER_INVALID_REQUEST');active.worker.postMessage('cancel');continue}
  if(frame.type!=='attempt'||active)throw Error('WORKER_INVALID_REQUEST');
  const worker=new Worker(new URL('fixture-attempt.js',import.meta.url),{workerData:frame,env:{...process.env,VILOX_SOCKET:frame.socket,VILOX_ATTEMPT_TOKEN:frame.token,VILOX_ATTEMPT_ID:frame.attemptId,VILOX_DEVICE_ID:frame.deviceId,VILOX_WORKSPACE:frame.workspaceId}}),threadId=worker.threadId;
  let response,crashed=false;
  const done=new Promise(resolve=>{worker.on('message',message=>{response=message});worker.on('error',()=>{crashed=true});worker.once('exit',code=>{active=undefined;writeFrame({type:'attemptResult',attemptId:frame.attemptId,pid:process.pid,threadId,retireLane:crashed||code!==0||!response,...(code===0&&response?response:{error:'WORKER_CONTEXT_CRASHED'})});resolve()})});
  active={attemptId:frame.attemptId,worker,done};
 }
 if(active)await active.worker.terminate();
}
`
