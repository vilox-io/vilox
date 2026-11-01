import http from "node:http";
import { mkdtemp, rm } from "node:fs/promises";
import { join } from "node:path";
import { tmpdir } from "node:os";
import assert from "node:assert/strict";
import Ajv2020 from "ajv/dist/2020.js";
import schema from "../dist/generated/schema.json" with { type: "json" };
import { installRuntime, makeContext } from "../dist/index.js";
const ajv=new Ajv2020({strict:false});ajv.addSchema(schema);
const validate=ajv.compile({$ref:schema.$id+"#/$defs/AttemptOperationRequest"});
export const nativeOutcome=(request,extra={})=>({operationId:request.params.operationId,status:"succeeded",observationRefs:[],inputRefs:[],evidenceRefs:[],...extra});
export async function nativeHost(run,handle=(request)=>nativeOutcome(request)) {
 const root=await mkdtemp(join(tmpdir(),"vilox-native-facade-")),socket=join(root,"rpc.sock"),calls=[],invalid=[];
 const server=http.createServer((req,res)=>{let body="";req.on("data",chunk=>body+=chunk);req.on("end",async()=>{
  const request=JSON.parse(body).params;calls.push(request);
  if(!validate(request))invalid.push({request,errors:structuredClone(validate.errors)});
  try {const result=await handle(request,req,res);if(!res.destroyed && !res.writableEnded)res.end(JSON.stringify({result}));}
  catch(error){res.end(JSON.stringify({error:{code:error.code||error.message,data:error.details}}));}
 });});
 await new Promise(resolve=>server.listen(socket,resolve));
 const controller=new AbortController();
 const runtime={mode:"attempt",deviceId:"fixture-device",execution:{phase:"body",index:0,operation:0,pending:new Set(),rejectedOperations:[],failures:[]},root,tests:[],assets:{},currentFile:"native.vilox.ts",signal:controller.signal,projectConfig:{run:{timeouts:{actionability:"2s"}}},fenced:false,frozen:false,token:"test",socket,workspaceId:"workspace",attemptId:"attempt"};
 installRuntime(runtime);const {context,cleanup}=await makeContext({options:{requires:{}}});
 try {await run(context,calls,runtime,controller);assert.deepEqual(invalid,[],"facade violated canonical Engine operation schema");}
 finally {await cleanup();await new Promise(resolve=>server.close(resolve));await rm(root,{recursive:true,force:true});}
}
