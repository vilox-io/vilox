import path from 'node:path';
import {pathToFileURL} from 'node:url';
import {SourceBundle} from './bundle.js';
import {SuiteReportSchema,finalSuiteResults,type Reporter,type ReporterWorkerRequest} from './report.js';

// Each reporting run gets a fresh module graph; helper edits cannot reuse an old ESM cache.
const request=await new Promise<ReporterWorkerRequest>(resolve=>process.once('message',(message:any)=>resolve(message.request)));
let source:SourceBundle|undefined;
try{
 source=new SourceBundle(request.bundle);
 const immutable=<T>(value:T):T=>{if(value&&typeof value==='object'){for(const child of Object.values(value))immutable(child);Object.freeze(value);}return value;};
 const report=immutable(SuiteReportSchema.parse(request.report));
 if(report.sourceHash!==request.bundle.hash)throw new Error('Reporter source bundle differs from final test results');
 const module=await import(pathToFileURL(path.resolve(request.root,request.module)).href),reporter:Reporter=typeof module.default==='function'?module.default(request.options??{}):module.default;
 if(!reporter||typeof reporter.onEnd!=='function')throw new Error('Custom reporter must export a Reporter or factory with onEnd');
 for(const result of finalSuiteResults(report.tests))await reporter.onTestEnd?.(immutable(result));
 await reporter.onEnd(report,{outputDir:request.outputDir});source.verify();
 process.send?.({type:'complete'});
}catch(error){process.send?.({type:'failed',error:error instanceof Error?error.message:String(error)});}
finally{source?.close();}
