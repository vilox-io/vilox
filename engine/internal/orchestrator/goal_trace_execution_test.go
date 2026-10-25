package orchestrator

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
)

// Run the Go-produced artifact with the actual Worker parser/executor. UI and
// model callbacks are controlled; this proves compilation order, not a phone.
func TestGoalTraceWorkerExecutesActionsBeforeTheirLaterTargets(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	sdk, err := filepath.Abs("../../../worker/dist/index.js")
	if err != nil {
		t.Fatal(err)
	}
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
			source, values, err := compileGoalFlow(contracts.GoalSpec{Goal: "Return then open search", AllowVision: modelRequired}, contracts.GoalResult{Status: "explored", Steps: []contracts.GoalTraceStep{first, {Operation: "tap", Params: map[string]any{"selector": map[string]any{"id": "search"}}, Portable: true}}})
			if err != nil {
				t.Fatal(err)
			}
			body, err := json.Marshal(map[string]any{"source": source, "values": values, "modelRequired": modelRequired})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			command := exec.CommandContext(ctx, node, "--input-type=module", "-e", goalTraceWorkerScript, sdk)
			command.Stdin = strings.NewReader(string(body))
			output, err := command.CombinedOutput()
			if err != nil {
				t.Fatalf("generated Flow did not execute in causal order: %v\n%s\nsource=%s", err, output, source)
			}
		})
	}
}

const goalTraceWorkerScript = `
import assert from 'node:assert/strict';
import http from 'node:http';
import {mkdtemp,rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {pathToFileURL} from 'node:url';
const {parseFlow,executeFlow,installRuntime}=await import(pathToFileURL(process.argv[1]).href);
let input='';for await(const chunk of process.stdin)input+=chunk;
const {source,values,modelRequired}=JSON.parse(input),events=[],calls=[];
const root=await mkdtemp(join(tmpdir(),'vilox-trace-order-')),socket=join(root,'engine.sock');
let ready=false;
const server=http.createServer((request,response)=>{
 let body='';request.on('data',part=>body+=part);request.on('end',()=>{
  const call=JSON.parse(body);calls.push(call.params.operation);
  response.setHeader('content-type','application/json');
  response.end(JSON.stringify({error:{code:'FUTURE_TARGET_NOT_PRESENT',message:'Search exists only after Back or the explicit model action'}}));
 });
});
try{
 await new Promise(resolve=>server.listen(socket,resolve));
 installRuntime({mode:'attempt',root,tests:[],assets:{},currentFile:'trace.flow',projectConfig:{},token:'test',socket,workspaceId:'w',attemptId:'a',fenced:false,frozen:true,signal:new AbortController().signal,
  execution:{phase:'body',index:0,operation:0,pending:new Set(),rejectedOperations:[],failures:[]}});
 const context={signal:new AbortController().signal,
  app:{terminate:async()=>events.push('terminate'),launch:async()=>events.push('launch')},
  ui:{key:async key=>{assert.equal(key,'Back');events.push('Back');ready=true;},
   locator:selector=>({click:async()=>{assert.equal(ready,true,'target used before preceding action');assert.equal(selector.id,'search');events.push('tap search');}})},
  agent:{act:async goal=>{assert.equal(goal,'Return then open search');events.push('act');ready=true;}}};
 await executeFlow(parseFlow(source),context,values);
 assert.deepEqual(calls,[],'compiler inserted a device wait absent from the recorded flow');
 assert.deepEqual(events,modelRequired?['terminate','launch','act','terminate']:['terminate','launch','Back','tap search','terminate']);
}finally{await new Promise(resolve=>server.close(resolve));await rm(root,{recursive:true,force:true});}
`

func TestGoalTraceKeepsExplicitWaitInItsRecordedPosition(t *testing.T) {
	params := map[string]any{"selector": map[string]any{"id": "loading"}, "condition": "visible", "expected": false}
	source, _, err := compileGoalFlow(contracts.GoalSpec{Goal: "Wait for loading to disappear"}, contracts.GoalResult{Status: "explored", Steps: []contracts.GoalTraceStep{{Operation: "wait", Params: params, Portable: true}, {Operation: "tap", Params: map[string]any{"selector": map[string]any{"id": "search"}}, Portable: true}}})
	if err != nil {
		t.Fatal(err)
	}
	var flow struct {
		Setup []any                        `json:"setup"`
		Steps []map[string]json.RawMessage `json:"steps"`
	}
	if err := json.Unmarshal([]byte(source), &flow); err != nil {
		t.Fatal(err)
	}
	if len(flow.Setup) != 2 || flow.Setup[0] != "terminate" || flow.Setup[1] != "launch" {
		t.Fatal("compiler invented setup conditions", flow.Setup)
	}
	expected, _ := json.Marshal(params)
	var actual any
	var want any
	json.Unmarshal(flow.Steps[0]["until"], &actual)
	json.Unmarshal(expected, &want)
	if !reflect.DeepEqual(actual, want) {
		t.Fatal("recorded wait changed", actual, want)
	}
}
