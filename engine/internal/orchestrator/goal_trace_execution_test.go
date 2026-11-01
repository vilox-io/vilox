package orchestrator

import (
	"context"
	"dev.vilox/engine/internal/contracts"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The compiled artifact is ordinary TypeScript registered by the real author
// SDK. Only UI/model callbacks are doubles; this is not device acceptance.
func TestGoalTraceWorkerExecutesActionsBeforeTheirLaterTargets(t *testing.T) {
	for _, modelRequired := range []bool{false, true} {
		name := "key-before-selector"
		if modelRequired {
			name = "model-before-selector"
		}
		t.Run(name, func(t *testing.T) {
			first := contracts.GoalTraceStep{Operation: "key", Params: map[string]any{"key": "Back"}, Portable: true}
			if modelRequired {
				first = contracts.GoalTraceStep{Operation: "vision", Params: map[string]any{"description": "Open the illustrated menu"}, ModelRequired: true}
			}
			source, err := compileGoalTypeScript(contracts.GoalSpec{Goal: "Return then open search", AllowVision: modelRequired}, contracts.GoalResult{Status: "explored", Steps: []contracts.GoalTraceStep{first, {Operation: "tap", Params: map[string]any{"selector": map[string]any{"id": "search"}}, Portable: true}}}, "")
			if err != nil {
				t.Fatal(err)
			}
			executeGoalTraceSource(t, source, modelRequired, nil)
		})
	}
}

func executeGoalTraceSource(t *testing.T, source string, modelRequired bool, wait map[string]any) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	sdk, err := filepath.Abs("../../../worker/dist/index.js")
	if err != nil {
		t.Fatal(err)
	}
	bundler, err := filepath.Abs("../../../worker/node_modules/esbuild/lib/main.js")
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]any{"source": source, "modelRequired": modelRequired, "wait": wait})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, node, "--input-type=module", "-e", goalTraceWorkerScript, sdk, bundler)
	command.Stdin = strings.NewReader(string(body))
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("generated TypeScript did not execute in causal order: %v\n%s\nsource=%s", err, output, source)
	}
}

const goalTraceWorkerScript = `
import assert from 'node:assert/strict';
import http from 'node:http';
import {mkdtemp,rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {pathToFileURL} from 'node:url';
const sdkURL=pathToFileURL(process.argv[1]).href;
const {installRuntime,runtime}=await import(sdkURL);
const {build}=await import(pathToFileURL(process.argv[2]).href);
let input='';for await(const chunk of process.stdin)input+=chunk;
const {source,modelRequired,wait}=JSON.parse(input),events=[],calls=[];
const root=await mkdtemp(join(tmpdir(),'vilox-trace-order-')),socket=join(root,'engine.sock');
let ready=false;
const server=http.createServer((request,response)=>{
 let body='';request.on('data',part=>body+=part);request.on('end',()=>{
  const call=JSON.parse(body);calls.push(call.params.operation);
  response.setHeader('content-type','application/json');
  if(wait && call.params.operation==='wait') {
   assert.deepEqual(call.params.params,wait,'explicit wait arguments changed');
   assert.equal(ready,false,'wait was moved after its later action');
   events.push('wait');ready=true;
   response.end(JSON.stringify({result:{status:'succeeded'}}));
  } else response.end(JSON.stringify({error:{code:'FUTURE_TARGET_NOT_PRESENT',message:'Search exists only after the recorded preceding action'}}));
 });
});
try{
 await new Promise(resolve=>server.listen(socket,resolve));
 installRuntime({mode:'collect',root,tests:[],assets:{},currentFile:'trace.vilox.ts',projectConfig:{},token:'test',socket,workspaceId:'w',attemptId:'a',fenced:false,frozen:false,signal:new AbortController().signal});
 const compiled=await build({stdin:{contents:source,sourcefile:'trace.vilox.ts',resolveDir:root,loader:'ts'},bundle:true,format:'esm',write:false,platform:'node',plugins:[{name:'test-sdk',setup(b){b.onResolve({filter:/^@vilox\/test$/},()=>({path:sdkURL,external:true}));}}]});
 await import('data:text/javascript;base64,'+Buffer.from(compiled.outputFiles[0].text).toString('base64'));
 const r=runtime();assert.equal(r.tests.length,1);r.mode='attempt';r.frozen=true;
 r.execution={phase:'body',index:0,operation:0,pending:new Set(),rejectedOperations:[],failures:[]};
 const context={signal:r.signal,
  app:{terminate:async()=>events.push('terminate'),launch:async()=>events.push('launch')},
  ui:{key:async key=>{assert.equal(key,'Back');events.push('Back');ready=true;},
   locator:selector=>({click:async()=>{assert.equal(ready,true,'target used before preceding action');assert.equal(selector.id,'search');events.push('tap search');}})},
  agent:{act:async goal=>{assert.equal(goal,'Return then open search');events.push('act');ready=true;}}};
 for(const h of r.hooks.filter(h=>h.stage==='beforeEach'))await h.fn(context);
 await r.tests[0].fn(context);
 for(const h of r.hooks.filter(h=>h.stage==='afterEach'))await h.fn(context);
 assert.deepEqual(calls,wait?['wait']:[],'compiler inserted an RPC absent from the recorded trace');
 assert.deepEqual(events,modelRequired?['terminate','launch','act','terminate']:['terminate','launch',wait?'wait':'Back','tap search','terminate']);
}finally{await new Promise(resolve=>server.close(resolve));await rm(root,{recursive:true,force:true});}
`

func TestGoalTraceKeepsExplicitWaitInItsRecordedPosition(t *testing.T) {
	params := map[string]any{"selector": map[string]any{"id": "loading"}, "condition": "visible", "expected": false}
	source, err := compileGoalTypeScript(contracts.GoalSpec{Goal: "Wait for loading to disappear"}, contracts.GoalResult{Status: "explored", Steps: []contracts.GoalTraceStep{{Operation: "wait", Params: params, Portable: true}, {Operation: "tap", Params: map[string]any{"selector": map[string]any{"id": "search"}}, Portable: true}}}, "")
	if err != nil {
		t.Fatal(err)
	}
	executeGoalTraceSource(t, source, false, params)
}
