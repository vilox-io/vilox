import test from 'node:test';import assert from 'node:assert/strict';
import {selectElements,SelectorSchema} from '@vela/device/selectors';
import {scrollToTarget} from '../../packages/device/dist/scroll.js';
import {targetRect} from '../../packages/device/dist/viewport.js';
import type {Element,Observation} from '../contracts.js';
const element=(id:string,parentId?:string,extra:Partial<Element>={}):Element=>({id,parentId,text:id,description:'',resourceId:id,className:'View',clickable:true,bounds:[0,0,100,100],...extra});
const obs=(elements:Element[]):Observation=>({id:'o',deviceId:'d',appId:'a',at:new Date().toISOString(),width:100,height:200,elements,tree:''});
test('nested scopes distinguish repeated cards across lists',()=>{
 const e=[element('left'),element('right'),element('card1','left',{text:'卡片'}),element('card2','right',{text:'卡片'}),element('b1','card1',{text:'下载'}),element('b2','card2',{text:'下载'})];
 const s=SelectorSchema.parse({text:'下载',within:[{resourceId:'right'},{text:'卡片'}]});assert.deepEqual(selectElements(e,s).map(x=>x.id),['b2']);
 assert.throws(()=>selectElements(e,{text:'下载',within:{text:'卡片'}}),/ambiguous/);
});
test('target geometry accounts for parent clipping and keyboard occlusion',()=>{
 const list=element('list',undefined,{scrollable:true,bounds:[0,0,100,150]});const target=element('target','list',{bounds:[10,120,90,190]});const keyboard=element('keyboard',undefined,{windowType:2,bounds:[0,140,100,200]});
 assert.deepEqual(targetRect(target,obs([list,target,keyboard])),[10,120,90,140]);
 assert.equal(targetRect({...target,bounds:[10,160,90,190]},obs([list,target,keyboard])),undefined);
});
test('scroll locates target inside explicit container without clicking it',async()=>{
 let swipes=0;const list=element('list',undefined,{scrollable:true,bounds:[0,0,100,180]});
 const read=async()=>obs([list,element('row','list',{text:'row'+swipes,bounds:[0,0,100,40]}),...(swipes?[element('target','list',{bounds:[10,50,90,90]})]:[])]);
 const result=await scrollToTarget(read,async action=>{assert.equal(action.type,'swipe');if(action.type==='swipe')assert.ok(action.fromY<.9);swipes++;},{resourceId:'target'},{container:{resourceId:'list'},direction:'up',maxSwipes:3,timeoutMs:2000});
 assert.equal(result.swipes,1);assert.equal(result.element.id,'target');
});
test('stuck list, cancellation and changed foreground never produce successful discovery',async()=>{
 const list=element('list',undefined,{scrollable:true});let swipes=0;
 await assert.rejects(scrollToTarget(async()=>obs([list]),async()=>{swipes++},{text:'absent'},{container:{text:'list'},direction:'up',maxSwipes:8,timeoutMs:2000}),/no observable progress/);assert.equal(swipes,2);
 await assert.rejects(scrollToTarget(async()=>obs([list]),async()=>{throw Error('must not act')},{text:'x'},{container:{text:'list'},direction:'up',maxSwipes:3,timeoutMs:1000,cancelled:()=>true}),/cancelled/);
 let reads=0;await assert.rejects(scrollToTarget(async()=>({...obs([list]),appId:reads++?'other':'a'}),async()=>{},{text:'x'},{container:{text:'list'},direction:'up',maxSwipes:3,timeoutMs:1000}),/context changed/);
});

test('preview coalesces readers, caches frames, and rejects obsolete ownership',async()=>{
 const {registerPreview,sharedPreview}=await import('../../packages/device/dist/preview.js');let captures=0;let resolve!:(b:Buffer)=>void;
 const close=registerPreview('preview-test','run',()=>{captures++;return new Promise(r=>{resolve=r})});
 const a=sharedPreview('preview-test','run'),b=sharedPreview('preview-test','run');assert.equal(captures,1);resolve(Buffer.from([255,216,255,217]));await Promise.all([a,b]);await sharedPreview('preview-test','run');assert.equal(captures,1);assert.deepEqual(await sharedPreview('preview-test','other'),{available:false});close();assert.deepEqual(await sharedPreview('preview-test','run'),{available:false});
});

test('closing preview retains ownership until a pending read settles and cannot publish that frame',async()=>{
 const {registerPreview,sharedPreview}=await import('../../packages/device/dist/preview.js');let resolve!:(b:Buffer)=>void;
 const close=registerPreview('preview-closing','old',()=>new Promise(r=>{resolve=r}));
 const pending=sharedPreview('preview-closing','old'),closing=close();
 assert.throws(()=>registerPreview('preview-closing','new',async()=>Buffer.alloc(0)),/owned/);
 assert.deepEqual(await sharedPreview('preview-closing','old'),{available:false});
 resolve(Buffer.from([255,216,255,217]));assert.deepEqual(await pending,{available:false});await closing;
 const next=registerPreview('preview-closing','new',async()=>Buffer.from([255,216,255,217]));
 try{assert.equal((await sharedPreview('preview-closing','new')).available,true);await close();assert.equal((await sharedPreview('preview-closing','new')).available,true);}finally{await next();}
});

test('PNG preview exposes acquisition metadata and clears failed stale frames before recovery',async t=>{
 const {registerPreview,sharedPreview}=await import('../../packages/device/dist/preview.js');
 const png=Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a1X8AAAAASUVORK5CYII=','base64');
 let reads=0;const close=registerPreview('preview-png','run',async()=>{reads++;if(reads===2)throw Error('capture unavailable');return reads===3?Buffer.from('corrupt'):png;},{mime:'image/png',source:'android-screencap'});
 t.mock.timers.enable({apis:['Date'],now:10000});
 try{
  assert.deepEqual(await sharedPreview('preview-png','foreign'),{available:false});assert.equal(reads,0);
  const first=await sharedPreview('preview-png','run');assert.equal(first.available,true);assert.ok('mime' in first);assert.equal(first.mime,'image/png');assert.equal(first.mode,'on-demand');assert.equal(first.timestampSource,'host-receive');assert.equal(first.sharedWithRecording,false);
  t.mock.timers.tick(1001);const failed=await sharedPreview('preview-png','run');assert.equal(failed.available,false);assert.ok('reason' in failed);assert.match(failed.reason!,/capture unavailable/);assert.equal('image' in failed,false);
  const corrupt=await sharedPreview('preview-png','run');assert.equal(corrupt.available,false);assert.ok('reason' in corrupt);assert.match(corrupt.reason!,/Invalid preview/);
  assert.equal((await sharedPreview('preview-png','run')).available,true);assert.equal(reads,4);
 }finally{await close();t.mock.timers.reset();}
});

test('machine device lease prevents two workspace roots claiming the same phone',async()=>{
 const {DeviceLock}=await import('../devices.js');const {Store}=await import('../store.js');const {mkdtemp}=await import('node:fs/promises');const os=await import('node:os');const path=await import('node:path');
 const a=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-lock-a-'))),b=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-lock-b-')));const first=new DeviceLock();await first.acquire(a,'same-phone');await assert.rejects(new DeviceLock().acquire(b,'same-phone'),/owned/);await first.release();const next=new DeviceLock();await next.acquire(b,'same-phone');await next.release();
});

test('inspector derives a card-scoped selector instead of an arbitrary index',async()=>{
 const {suggestSelector}=await import('@vela/device/selectors');const e=[element('card1',undefined,{text:'第一卡'}),element('card2',undefined,{text:'第二卡'}),element('b1','card1',{resourceId:'button',text:'下载'}),element('b2','card2',{resourceId:'button',text:'下载'})];
 const suggested=suggestSelector(e[3]!,e);assert.ok(suggested?.within);assert.deepEqual(selectElements(e,suggested).map(e=>e.id),['b2']);
});

test('WebView discovery includes same-UID App subprocesses but excludes name lookalikes',async()=>{
 const {createServer}=await import('node:http');const {AndroidWebViews}=await import('../../packages/device/dist/webview.js');
 const server=createServer((_q,r)=>{r.setHeader('content-type','application/json');r.end(JSON.stringify([{type:'page',id:'page',url:'https://fixture.test',webSocketDebuggerUrl:'ws://localhost/devtools/page/page'}]));});await new Promise<void>(r=>server.listen(0,'127.0.0.1',r));const address=server.address() as {port:number};const forwarded:string[]=[];
 const transport={adb:async(args:string[])=>{if(args[0]==='forward'&&args[1]==='tcp:0'){forwarded.push(args[2]!);return Buffer.from(String(address.port));}return Buffer.from('');},shell:async(args:string[])=>Buffer.from(args[0]==='pidof'?'10':args[0]==='ps'?'PID UID NAME\n10 10001 app.test\n11 10001 app.test:ads\n12 10002 app.test:other\n13 10001 app.testing':'@webview_devtools_remote_10\n@webview_devtools_remote_11\n@webview_devtools_remote_12\n@webview_devtools_remote_13')};
 const view=new AndroidWebViews(transport,'device');try{assert.equal((await view.list('app.test')).length,2);assert.deepEqual(forwarded,['localabstract:webview_devtools_remote_10','localabstract:webview_devtools_remote_11']);}finally{await view.close();await new Promise<void>((r,j)=>server.close(e=>e?j(e):r()));}
});

test('known floating controls are excluded without treating an ancestor as an obstruction',()=>{
 const root=element('root',undefined,{bounds:[0,0,100,200]}),button=element('button','root',{bounds:[60,10,100,50]}),label=element('label','button',{bounds:[65,10,100,50],clickable:false}),overlay=element('overlay','root',{bounds:[70,20,100,70]});
 const observation=obs([root,button,label,overlay]);
 assert.deepEqual(targetRect(label,observation),[65,10,100,20]);
 assert.equal(targetRect(label,obs([root,button,label,{...overlay,bounds:[60,0,100,60]}])),undefined);
 assert.deepEqual(targetRect(label,obs([root,button,label,{...overlay,visible:false}])),label.bounds);
});

test('known lower drawing-order sibling does not occlude a title, but unknown or upper siblings still do',()=>{
 const root=element('root',undefined,{bounds:[0,0,100,200],clickable:false});
 const title=element('title','root',{bounds:[10,20,90,40],clickable:false,drawingOrder:3});
 const background=element('image','root',{bounds:[0,0,100,100],drawingOrder:1});
 assert.deepEqual(targetRect(title,obs([root,title,background])),title.bounds);
 assert.equal(targetRect(title,obs([root,title,{...background,drawingOrder:4}])),undefined);
 assert.equal(targetRect(title,obs([root,title,{...background,drawingOrder:undefined}])),undefined);
 assert.equal(targetRect(title,obs([root,title,{...background,parentId:'other'}])),undefined);
});
