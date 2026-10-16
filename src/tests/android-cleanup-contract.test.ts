import assert from 'node:assert/strict';
import test from 'node:test';
import {createServer,type Socket} from 'node:net';
import {AndroidDriver,AndroidTreeReader,ActionRejectedError,SUPPORTED_COLLECTOR_REVISION} from '@vilox/device/integration';
import type {Device} from '@vilox/device/protocol';

const device:Device={id:'cleanup-contract-fixture',name:'Cleanup fixture',platform:'android',kind:'simulator',status:'device'};

test('Android cleanup retains shared forwards after a dependent reader fails and retries the original reader',async()=>{
  for(const failed of ['frameSources','webviews','treeReader']){
    const driver=new AndroidDriver(device),owned=driver as any,order:string[]=[];
    let fail=true;
    for(const name of ['frameSources','webviews','treeReader','forwardOwner'])owned[name]={close:async()=>{order.push(name);if(name===failed&&fail)throw Error(name+' is not quiescent');}};
    await assert.rejects(driver.close(),new RegExp(failed));
    assert.deepEqual(order,['frameSources','webviews','treeReader']);
    fail=false;order.length=0;
    await driver.close();
    assert.deepEqual(order,['frameSources','webviews','treeReader','forwardOwner']);
  }
});

test('independent cleanup failures remain visible without releasing their shared transport',async()=>{
  const driver=new AndroidDriver(device),owned=driver as any,order:string[]=[];
  for(const name of ['frameSources','webviews','treeReader','forwardOwner'])owned[name]={close:async()=>{order.push(name);if(name!=='forwardOwner')throw Error(name+' failed');}};
  await assert.rejects(driver.close(),(error:any)=>error instanceof AggregateError&&error.errors.length===3);
  assert.deepEqual(order,['frameSources','webviews','treeReader']);
});

async function helper(){
  const sockets=new Set<Socket>(),commands:string[]=[],removals:string[]=[];
  let dropAction=false,wrongInstance=false;
  const server=createServer(socket=>{
    sockets.add(socket);socket.on('close',()=>sockets.delete(socket));let input=Buffer.alloc(0);
    socket.on('data',chunk=>{
      input=Buffer.concat([input,Buffer.from(chunk)]);if(input.length<4||input.length<input.readUInt32BE(0)+4)return;
      const request=JSON.parse(input.toString('utf8',4));commands.push(request.command);
      if(request.command==='action'&&dropAction){socket.end();return;}
      const value={protocol:1,collectorRevision:SUPPORTED_COLLECTOR_REVISION,requestId:request.requestId,recoveryProtocol:1,...(request.settleRequestId?{settlement:{requestId:request.settleRequestId,status:'settled'}}:{}),instance:wrongInstance?'replacement':'original',busy:false,ok:true,connected:true,screenshotBackend:'accessibility',phase:'idle',appId:'dev.vilox.demo',activeWindowId:9,snapshotId:'original:1',capturedAtMs:Date.now(),screen:{width:100,height:100,rotation:0},hierarchy:[{windowId:9,package:'dev.vilox.demo',bounds:[0,0,100,100],children:[]}],treeComplete:true,treeScope:'all-unfiltered-windows',actionsAvailable:true};
      const body=Buffer.from(JSON.stringify(value)),header=Buffer.alloc(4);header.writeUInt32BE(body.length);socket.end(Buffer.concat([header,body]));
    });
  });
  await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));const address=server.address();assert.ok(address&&typeof address!=='string');
  const reader=new AndroidTreeReader({adb:async args=>{if(args[1]==='--remove'){removals.push(args[2]!);return Buffer.alloc(0);}return Buffer.from(String(address.port));},shell:async args=>Buffer.from(args[0]==='pm'?'package:dev.vilox.helper':'dev.vilox.helper/.TreeService')},device.id);
  const stop=async()=>{for(const socket of sockets)socket.destroy();if(server.listening)await new Promise<void>((resolve,reject)=>server.close(error=>error?reject(error):resolve()));};
  return{reader,commands,removals,stop,drop:()=>{dropAction=true;},replace:()=>{wrongInstance=true;},restore:()=>{wrongInstance=false;}};
}

test('connect refusal before action write is not dispatched and does not create native pending work',async()=>{
  const h=await helper();try{
    await h.reader.read();await h.stop();
    await assert.rejects(h.reader.action({operation:'tap'}),(error:any)=>error instanceof ActionRejectedError&&error.code==='HELPER_REQUEST_NOT_SENT'&&error.dispatched===false&&(error as any).diagnostic.stage==='connect'&&typeof (error as any).diagnostic.requestId==='string');
    const before=h.commands.length;await h.reader.close();
    assert.equal(h.commands.length,before);assert.equal(h.removals.length,1);
  }finally{await h.stop();}
});

test('a sent request losing its response retains the channel until same-instance cleanup proof',async()=>{
  const h=await helper();try{
    await h.reader.read();h.drop();
    await assert.rejects(h.reader.action({operation:'tap'}),(error:any)=>error.code==='HELPER_CONNECTION_CLOSED'&&!(error instanceof ActionRejectedError));
    h.replace();await assert.rejects(h.reader.close(),/instance changed/);assert.equal(h.removals.length,0);
    h.restore();await h.reader.close();assert.equal(h.removals.length,1);assert.equal(h.commands.filter(command=>command==='action').length,1);
  }finally{await h.stop();}
});
