import assert from 'node:assert/strict';import {readFile,mkdir,writeFile} from 'node:fs/promises';import path from 'node:path';import {pathToFileURL} from 'node:url';
const [baseArg,outputArg]=process.argv.slice(2);assert.ok(baseArg&&outputArg&&process.argv.length===4);const base=path.resolve(baseArg),output=path.resolve(outputArg),{parseAppFilePushFrames,AppFilePushUnknownError,NativeAppFilePushRejected,NativeAppFilePushRequest}=await import(pathToFileURL(path.join(base,'app-file-push-contract.js')).href);
await mkdir(output,{mode:0o700});const report={scope:'Strict native push receipt contract using retained actual simulator wire frames and independent journal/stat evidence, plus corruption/exit tests. No new simulator operation, public source staging, public push or UI acceptance.',passed:false,checks:[],cleanupErrors:[]};
const wire=frames=>Buffer.from(frames.map(value=>JSON.stringify(value)).join('\n')+'\n'),check=(name,run)=>{run();report.checks.push(name);},root=path.resolve(import.meta.dirname,'../../work/vela-enterprise-goal/app-files/push-validation');
try{
 let example,directExample;
 for(const platform of ['android','ios','harmony']){
  const source=path.join(root,platform+'-publication/report.json'),r=JSON.parse(await readFile(source,'utf8'));assert.equal(r.passed,true);assert.equal(r.closed,true);
  for(const native of r.native.filter(value=>value.request.operation==='push')){
   const {request,frames,code}=native,retained=r.pushes.find(value=>value.request.transferId===request.transferId),expected={owner:frames[0].owner,uid:frames[0].uid,pid:frames[0].pid,parentIdentity:r.fixture.identity,sourceIdentity:retained?.journal?.sourceIdentity??r.source.identity},transport={code,signal:null};
   if(retained?.admissionRejected||frames.length===2)check(platform+' actual two-frame refusal '+request.transferId+(retained?.unknown?' on later blocked attempt; original outcome stays unknown':''),()=>{assert.equal(frames[1].error,'PUSH_ADMISSION_REJECTED');assert.throws(()=>parseAppFilePushFrames(wire(frames),request,expected,transport),NativeAppFilePushRejected);});
   else if(retained?.unknown)check(platform+' actual dispatched unknown '+request.transferId,()=>assert.throws(()=>parseAppFilePushFrames(wire(frames),request,expected,transport),AppFilePushUnknownError));
   else{check(platform+' actual '+request.publication+' '+request.mode+' '+request.bytes+' bytes completion',()=>assert.deepEqual(parseAppFilePushFrames(wire(frames),request,expected,transport).result,retained.result));if(platform==='ios')example={request,frames,expected,transport};if(request.publication==='direct')directExample={request,frames,expected,transport};}
  }
 }
 assert.ok(example);const {request,frames,expected,transport}=example,unknown=(data,scope=expected,exit=transport)=>assert.throws(()=>parseAppFilePushFrames(data,request,scope,exit),AppFilePushUnknownError);
 for(const field of ['sourcePath','mode','publication','bytes','sha256','timeoutMs'])check('request requires explicit '+field,()=>{const value={...request};delete value[field];assert.equal(NativeAppFilePushRequest.safeParse(value).success,false);});
 check('same source and destination refused',()=>assert.equal(NativeAppFilePushRequest.safeParse({...request,sourcePath:request.path}).success,false));
 for(const exit of [{code:1,signal:null},{code:null,signal:null},{code:0,signal:'SIGTERM'}])check('complete wire cannot hide abnormal exit '+JSON.stringify(exit),()=>unknown(wire(frames),expected,exit));
 for(const field of ['owner','uid','pid','parentIdentity','sourceIdentity'])check('foreign '+field+' remains unknown',()=>unknown(wire(frames),{...expected,[field]:typeof expected[field]==='number'?expected[field]+1:field==='owner'?'foreign':'999:1:2'}));
 for(const index of [1,2,3,4])check('missing ordered native frame '+index+' remains unknown',()=>unknown(wire(frames.filter((_,i)=>i!==index))));
 for(const [index,key,value] of [[2,'journalName','foreign.json'],[2,'temporaryName','foreign.part'],[2,'temporaryIdentity','999:2:3'],[3,'sha256','0'.repeat(64)],[4,'targetIdentity','999:2:4'],[4,'journalIdentity','999:2:5'],[4,'namespaceAtomic',false]])check('corrupt frame '+index+' '+key+' remains unknown',()=>{const changed=structuredClone(frames);changed[index][key]=value;unknown(wire(changed));});
 check('duplicate JSON receipt key remains unknown',()=>unknown(Buffer.from(wire(frames).toString().replace('"completed":true','"completed":false,"completed":true'))));
 check('trailing byte remains unknown',()=>unknown(Buffer.concat([wire(frames),Buffer.from('x')])));
 check('invalid UTF8 remains unknown',()=>unknown(Buffer.concat([Buffer.from([255]),wire(frames)])));
 check('receipt bound enforced',()=>unknown(Buffer.alloc(16385,32)));
 check('post-dispatch errno13 never becomes refusal or success',()=>{
  const error={protocol:1,error:'MUTATION_OUTCOME_UNKNOWN',phase:'commit-create',errno:13};assert.throws(()=>parseAppFilePushFrames(wire([...frames.slice(0,4),error]),request,expected,{code:1,signal:null}),value=>value instanceof AppFilePushUnknownError&&value.nativeFailure.errno===13&&!(value instanceof NativeAppFilePushRejected));
 });
 check('refusal needs complete transport',()=>{const refused=[frames[0],{protocol:1,error:'PUSH_ADMISSION_REJECTED'}];unknown(wire(refused),expected,{code:null,signal:null});unknown(wire(refused),expected,{code:1,signal:'SIGTERM'});});
 for(const code of ['PROTECTED_TOOL_PATH','PROTECTION_UNAVAILABLE'])check('complete protected refusal '+code,()=>assert.throws(()=>parseAppFilePushFrames(wire([frames[0],{protocol:1,error:code}]),request,expected,{code:1,signal:null}),value=>value instanceof NativeAppFilePushRejected&&value.nativeCode===code));
 assert.ok(directExample);
 for(const [index,key,value] of [[4,'transferId','0'.repeat(32)],[4,'targetIdentity','999:2:3'],[5,'namespaceAtomic',true],[5,'targetIdentity',directExample.frames[2].temporaryIdentity]])check('direct publication cannot hide foreign '+index+' '+key,()=>{
  const changed=structuredClone(directExample.frames);changed[index][key]=value;assert.throws(()=>parseAppFilePushFrames(wire(changed),directExample.request,directExample.expected,directExample.transport),AppFilePushUnknownError);
 });
 report.passed=true;
}catch(error){report.error=String(error.stack??error);}
await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2)+'\n',{mode:0o600});console.log(JSON.stringify({output,passed:report.passed,checks:report.checks.length,error:report.error}));if(!report.passed)process.exitCode=1;
