import assert from 'node:assert/strict';
import {spawn} from 'node:child_process';
import {randomBytes,randomInt} from 'node:crypto';
import {createConnection,createServer} from 'node:net';
import {fileURLToPath} from 'node:url';
import {hdc,hdcPath} from '../packages/device/dist/harmony-transport.js';
import {harmonyRunnerAssets} from '../packages/device/experimental-dist/harmony-runner.js';

const serial=process.argv[2];
if(!/^127\.0\.0\.1:\d+$/.test(serial??''))throw Error('Provide an explicit Harmony simulator serial');
process.env.VELA_DEVICE_ASSETS??=fileURLToPath(new URL('../bin/',import.meta.url));

async function freePort(){
 const server=createServer();
 await new Promise((resolve,reject)=>{server.once('error',reject);server.listen(0,'127.0.0.1',resolve);});
 const port=server.address().port;
 await new Promise(resolve=>server.close(resolve));
 return port;
}
async function reply(port,token){
 const socket=createConnection({host:'127.0.0.1',port});
 try{return await new Promise((resolve,reject)=>{
  let buffer='';
  const timer=setTimeout(()=>{socket.destroy();reject(Error('Bridge response timed out'));},5000);
  const finish=(error,value)=>{clearTimeout(timer);error?reject(error):resolve(value);};
  socket.on('error',error=>finish(error));
  socket.on('data',bytes=>{buffer+=bytes.toString('utf8');const end=buffer.indexOf('\n');if(end>=0){try{finish(undefined,JSON.parse(buffer.slice(0,end)));}catch(error){finish(error);}}});
  socket.on('close',()=>{if(!buffer.includes('\n'))finish(Error('Bridge closed without a response'));});
  socket.on('connect',()=>socket.write(JSON.stringify({id:1,token,op:'health'})+'\n'));
 });}finally{socket.destroy();}
}

const assets=await harmonyRunnerAssets('simulator');
await hdc(serial,['install','-r',assets.main],30000);
await hdc(serial,['install','-r',assets.test],30000);
const remotePort=randomInt(20000,60000),localPort=await freePort(),token=randomBytes(32).toString('hex');
const runner=spawn(await hdcPath(),['-t',serial,'shell','aa','test','-b',assets.bundle,'-m','entry_test',
 '-s','unittest','/ets/testrunner/OpenHarmonyTestRunner','-s','class','VelaBridge#serve',
 '-s','token',token,'-s','port',String(remotePort),'-s','timeout','60000'],{stdio:['ignore','pipe','pipe']});
let forwarded=false;
try{
 await new Promise((resolve,reject)=>{
  let output='';
  const timer=setTimeout(()=>reject(Error('Bridge did not start: '+output.slice(-500))),30000);
  const capture=bytes=>{output=(output+bytes.toString()).slice(-2000);if(output.includes('VELA_BRIDGE_READY '+remotePort)){clearTimeout(timer);resolve();}};
  runner.stdout.on('data',capture);runner.stderr.on('data',capture);
  runner.once('exit',code=>{clearTimeout(timer);reject(Error('Bridge exited before readiness: '+code+' '+output.slice(-500)));});
 });
 await hdc(serial,['fport',`tcp:${localPort}`,`tcp:${remotePort}`],5000);forwarded=true;
 const denied=await reply(localPort,'0'.repeat(64));
 assert.equal(denied.ok,false);
 assert.match(denied.error,/Unauthorized/);
 const accepted=await reply(localPort,token);
 assert.equal(accepted.ok,true);
 assert.equal(accepted.protocol,1);
 await new Promise((resolve,reject)=>{
  if(runner.exitCode!==null)return resolve();
  const timer=setTimeout(()=>reject(Error('Bridge did not exit after authenticated client closed')),5000);
  runner.once('exit',()=>{clearTimeout(timer);resolve();});
 });
 console.log(JSON.stringify({status:'passed',serial,unauthorizedFirstConnectionRejected:true,subsequentAuthenticatedConnectionAccepted:true}));
}finally{
 if(runner.exitCode===null)runner.kill('SIGTERM');
 if(forwarded)await hdc(serial,['fport','rm',`tcp:${localPort}`,`tcp:${remotePort}`],5000).catch(()=>{});
}
