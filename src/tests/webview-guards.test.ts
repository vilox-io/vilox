import test from 'node:test';
import assert from 'node:assert/strict';
import {createServer} from 'node:http';
import {chromium,type CDPSession} from '@playwright/test';
import {AndroidWebViews} from '../../packages/device/dist/webview.js';
import {ActionRejectedError} from '../../packages/device/dist/errors.js';

// Real Chromium executes the production-generated DOM expression. Only discovery and
// WebSocket delivery are bridged, allowing deterministic protocol faults without a device.
test('WebView guards execute against current Chromium DOM and explicit CDP context',async t=>{
 const browser=await chromium.launch({headless:true,executablePath:process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE??'/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',args:['--no-proxy-server']});
 const page=await browser.newPage(),requests:any[]=[],closing:Promise<unknown>[]=[];
 let fault:'none'|'missing-unique'|'duplicate-main'|'protocol'|'navigate'='none';let discoveryFailed=false;
 const server=createServer((_q,r)=>{if(discoveryFailed){r.statusCode=503;r.end('Controlled unavailable discovery');return;}r.setHeader('content-type','application/json');r.end(JSON.stringify([{type:'page',id:'fixture',url:'about:blank',webSocketDebuggerUrl:'ws://localhost/devtools/page/fixture'}]));});
 await new Promise<void>(r=>server.listen(0,'127.0.0.1',r));const port=(server.address() as {port:number}).port;
 class BridgeSocket extends EventTarget{
  static OPEN=1;readyState=0;private cdp?:CDPSession;
  constructor(_url:string){super();void page.context().newCDPSession(page).then(cdp=>{
   this.cdp=cdp;
   for(const method of ['Runtime.executionContextCreated','Runtime.executionContextDestroyed','Runtime.executionContextsCleared'] as const)cdp.on(method,params=>{
    if(method==='Runtime.executionContextCreated'&&fault==='missing-unique')params={...params,context:{...(params as any).context,uniqueId:undefined}} as any;
    this.message({method,params});
    if(method==='Runtime.executionContextCreated'&&fault==='duplicate-main'&&(params as any).context.auxData?.isDefault)this.message({method,params:{context:{...(params as any).context,id:999999,uniqueId:'another-document'}}});
   });
   this.readyState=1;this.dispatchEvent(new Event('open'));
  }).catch(()=>this.dispatchEvent(new Event('error')));}
  private message(value:unknown){if(this.readyState===1)this.dispatchEvent(new MessageEvent('message',{data:JSON.stringify(value)}));}
  send(raw:string){const request=JSON.parse(raw);requests.push(request);void(async()=>{
   try{
    if(fault==='protocol'&&request.method==='Runtime.enable')throw Error('Controlled setup failure');
    const result=await this.cdp!.send(request.method,request.params);
    if(fault==='navigate'&&request.params?.expression==='({timeOrigin:performance.timeOrigin,now:performance.now()})')await page.goto('data:text/html,<input id="name" value="replacement">');
    this.message({id:request.id,result});
   }catch{this.message({id:request.id,error:{message:'Controlled protocol failure'}});}
  })();}
  close(){if(this.readyState===3)return;this.readyState=3;this.dispatchEvent(new Event('close'));if(this.cdp)closing.push(this.cdp.detach());}
 }
 const originalSocket=globalThis.WebSocket;globalThis.WebSocket=BridgeSocket as any;
 const transport={adb:async(args:string[])=>Buffer.from(args[1]==='tcp:0'?String(port):''),shell:async(args:string[])=>Buffer.from(args[0]==='pidof'?'10':args[0]==='ps'?'10 10001 app.test':'@webview_devtools_remote_10')};
 const view=new AndroidWebViews(transport,'fixture');
 const action=(selector='#name')=>({type:'fill' as const,targetId:'webview_devtools_remote_10:fixture',expectedUrl:'about:blank',selector,text:'中文 🎯'});
 const reset=async(html='<input id="name">')=>{fault='none';discoveryFailed=false;requests.length=0;await page.goto('about:blank');await page.setContent(html);};
 try{
  await t.test('Unicode fill confirms live value; CDP commands bind one unique default main context without CSP bypass',async()=>{
   await reset();const result:any=await view.execute('app.test',action());assert.equal(result.value,'中文 🎯');assert.equal(await page.locator('#name').inputValue(),'中文 🎯');
   const evaluations=requests.filter(r=>r.method==='Runtime.evaluate');assert.equal(evaluations.length,2);
   assert.ok(evaluations[0].params.uniqueContextId);assert.equal(evaluations[0].params.uniqueContextId,evaluations[1].params.uniqueContextId);
   for(const request of evaluations){assert.equal(request.params.allowUnsafeEvalBlockedByCSP,false);assert.equal('contextId' in request.params,false);}
  });
  await t.test('missing and ambiguous main context and setup failures reject before a mutation command',async()=>{
   for(const mode of ['missing-unique','duplicate-main','protocol'] as const){await reset();fault=mode;await assert.rejects(view.execute('app.test',action()),ActionRejectedError);assert.equal(requests.some(r=>r.method==='Runtime.evaluate'),false);assert.equal(await page.locator('#name').inputValue(),'');}
  });
  await t.test('changed target and unavailable discovery reject before any evaluation command',async()=>{
   await reset();await assert.rejects(view.execute('app.test',{...action(),targetId:'foreign-target'}),ActionRejectedError);assert.equal(requests.length,0);
   discoveryFailed=true;await assert.rejects(view.execute('app.test',action()),ActionRejectedError);assert.equal(requests.length,0);
  });
  await t.test('document replacement cannot redirect a mutation to the new document',async()=>{
   await reset();fault='navigate';await assert.rejects(view.execute('app.test',action()),error=>!(error instanceof ActionRejectedError)&&String(error).includes('outcome unknown'));assert.equal(await page.locator('#name').inputValue(),'replacement');
  });
  await t.test('focus or input replacement and readonly transition retain uncertain receipts',async()=>{
   for(const handler of ['onfocus="this.outerHTML=\'<input id=name>\'"','onfocus="this.readOnly=true"','oninput="this.outerHTML=\'<input id=name>\'"']){
    await reset('<input id="name" '+handler+'>');await assert.rejects(view.execute('app.test',action()),error=>!(error instanceof ActionRejectedError)&&String(error).includes('outcome unknown'));assert.equal(await page.locator('#name').inputValue(),'');
   }
  });
  await t.test('noneditable checkbox, transparent ancestor and ambiguous selector reject before mutation',async()=>{
   for(const html of ['<input id=name type=checkbox value=original>','<div style="opacity:0"><input id=name></div>','<input id=name><input id=name>']){await reset(html);await assert.rejects(view.execute('app.test',action()),ActionRejectedError);}
   const packet:any=await view.execute('app.test',{type:'inspect',targetId:'webview_devtools_remote_10:fixture'});assert.equal(packet.elements.length,2);
  });
  await t.test('inspection declares its actual query, selected-root scope and truncation count',async()=>{
   await reset('<div id="excluded">Unlisted node</div><input id="name">');
   const first:any=await view.execute('app.test',{type:'inspect',targetId:'webview_devtools_remote_10:fixture'});
   assert.equal(first.complete,true);assert.equal(first.totalElements,1);assert.equal(first.elementQuery,'input,button,a,[role],textarea,select,h1,h2,h3,p,iframe');assert.deepEqual(first.elements.map((e:any)=>e.id),['name']);
   await page.evaluate(()=>{for(let i=0;i<1000;i++)document.body.append(document.createElement('button'));});
   const truncated:any=await view.execute('app.test',{type:'inspect',targetId:'webview_devtools_remote_10:fixture'});assert.equal(truncated.complete,false);assert.equal(truncated.totalElements,1001);assert.equal(truncated.elements.length,1000);
  });
  await t.test('renderer continuation after host timeout cannot focus, fill or fire input',async()=>{
   await reset('<input id="name" onfocus="document.body.dataset.focused=\'yes\'" oninput="document.body.dataset.changed=\'yes\'">');
   await page.evaluate(()=>{window.requestAnimationFrame=callback=>window.setTimeout(()=>callback(performance.now()),8500);});
   await assert.rejects(view.execute('app.test',action()),error=>!(error instanceof ActionRejectedError)&&String(error).includes('timed out'));
   // Let the original renderer continuation actually resume, then read the same document.
   await page.waitForTimeout(700);assert.equal(await page.locator('#name').inputValue(),'');assert.deepEqual(await page.evaluate(()=>({...document.body.dataset})),{});
  });
 }finally{globalThis.WebSocket=originalSocket;await view.close();await Promise.all(closing);await browser.close();await new Promise<void>((resolve,reject)=>server.close(error=>error?reject(error):resolve()));}
});
