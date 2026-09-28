import {readFile,writeFile,mkdir} from 'node:fs/promises';
import {spawn} from 'node:child_process';
import {parseArgs} from 'node:util';
import {createRequire} from 'node:module';
import {fileURLToPath} from 'node:url';
import path from 'node:path';
import os from 'node:os';
import {RegressionSuite,verdictExit} from './contract.js';
import {randomUUID,createHash} from 'node:crypto';
const id=(prefix:string)=>prefix+'_'+randomUUID();
const bytesHash=(value:Buffer)=>createHash('sha256').update(value).digest('hex');
export interface StrategyFactory {module:string;exportName:string;validate?:()=>void}
export interface RunnerOptions {strategies?:Record<string,StrategyFactory>}

/** No desktop service or model is required. Playwright uses only device fixtures. */
export async function regressionMain(args:string[],options:RunnerOptions={}){
 const {values,positionals}=parseArgs({args,allowPositionals:true,options:{agent:{type:'string'},file:{type:'string'},home:{type:'string'},devices:{type:'string'},device:{type:'string',short:'d'},output:{type:'string',short:'o'},help:{type:'boolean',short:'h'},json:{type:'boolean'}}});
 if(values.help){console.log('vela test suite.json --devices SERIAL1,SERIAL2 [--home PATH] [--output PATH] [--agent off|REGISTERED_STRATEGY]\nvela case validate --file suite.json\nExplicit steps and independent UI assertions. No browser or desktop required.');return;}
 const validate=positionals[0]==='validate';
 const positionalFile=positionals[validate?1:0];
 if(positionals.length>(validate?2:1)||values.file&&positionalFile||!values.file&&!positionalFile)throw Error('Expected one suite file; use vela test suite.json or vela case validate suite.json');
 const suite=RegressionSuite.parse(JSON.parse(await readFile(path.resolve(values.file??positionalFile!),'utf8')));
 if(validate){console.log(JSON.stringify({valid:true,suiteId:suite.id,cases:suite.cases.length,platform:suite.platform}));return;}
 const agentMode=values.agent??'off';
 const strategy=agentMode==='off'?undefined:options.strategies?.[agentMode];
 if(agentMode!=='off'&&!strategy)throw Error('Unknown agent; choose off or an explicitly registered strategy');
 if(strategy){if(new URL(strategy.module).protocol!=='file:')throw Error('Strategy must be a local registered module');strategy.validate?.();}
 if(suite.cases.some(c=>c.goal)&&agentMode==='off')throw Error('Goal cases require an explicitly selected --agent');
 if(values.device&&values.devices)throw Error('Choose --device or --devices');
 const deviceIds=(values.devices??values.device??'').split(',').map(s=>s.trim()).filter(Boolean);
 if(!deviceIds.length||new Set(deviceIds).size!==deviceIds.length)throw Error('Explicit unique device IDs are required');
 const root=path.resolve(values.home??process.env.VELA_DEVICE_HOME??path.join(process.env.VELA_HOME??path.join(os.homedir(),'.vela'),'device-runtime'));
 const runId=id('regression'),directory=path.resolve(values.output??path.join(root,'regressions',runId));
 // Exclusive directory prevents overwriting an earlier run or another caller's evidence.
 await mkdir(path.dirname(directory),{recursive:true,mode:0o700});await mkdir(directory,{mode:0o700});
 const suiteFile=path.join(directory,'suite.json'),suiteText=JSON.stringify(suite,null,2)+'\n';
 await writeFile(suiteFile,suiteText,{mode:0o600});
 const outputFile=path.join(directory,'report.json'),configFile=path.join(directory,'playwright.config.mjs');
 const configuration={testDir:fileURLToPath(new URL('.',import.meta.url)),testMatch:'cases.spec.js',fullyParallel:true,workers:deviceIds.length,retries:0,timeout:120000,outputDir:path.join(directory,'evidence'),reporter:[[fileURLToPath(new URL('reporter.js',import.meta.url)),{outputFile}]]};
 await writeFile(configFile,'export default '+JSON.stringify(configuration,null,2)+';\n',{mode:0o600});
 await writeFile(path.join(directory,'manifest.json'),JSON.stringify({runId,suiteId:suite.id,suiteHash:bytesHash(Buffer.from(suiteText)),deviceIds,root,createdAt:new Date().toISOString(),agentMode},null,2)+'\n',{mode:0o600});
 const cli=createRequire(import.meta.url).resolve('@playwright/test/cli');
 const child=spawn(process.execPath,[cli,'test','--config',configFile],{stdio:['ignore','pipe','pipe'],env:{...process.env,VELA_REGRESSION_CONFIG:JSON.stringify({root,deviceIds,suiteFile,agentMode,strategy:strategy?{module:strategy.module,exportName:strategy.exportName}:undefined})}});
 child.stdout.pipe(process.stderr);child.stderr.pipe(process.stderr);
 const interrupt=()=>child.kill('SIGINT');process.on('SIGINT',interrupt);process.on('SIGTERM',interrupt);
 let code:number|null;
 try{code=await new Promise<number|null>((resolve,reject)=>{child.once('error',reject);child.once('exit',resolve);});}
 finally{process.off('SIGINT',interrupt);process.off('SIGTERM',interrupt);}
 let report:any;
 try{report=JSON.parse(await readFile(outputFile,'utf8'));}
 catch{report={verdict:'uncertain',reason:'Runner stopped without a final report; inspect device receipts before retrying',exitCode:code};}
 if(code!==0&&report.verdict==='passed')report={...report,verdict:'uncertain',reason:'Runner exited unsuccessfully after producing a passed report'};
 console.log(JSON.stringify({runId,directory,...report},null,2));
 process.exitCode=verdictExit[report.verdict as keyof typeof verdictExit]??3;
}
