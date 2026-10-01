import assert from 'node:assert/strict';
import net from 'node:net';
import tls from 'node:tls';

// Uses only the owned loopback proxy, with an empty client trust store. It
// neither contacts an upstream endpoint nor changes host/device trust.
export async function assertRejectedTLS(worker,info,readArchive){
 const address=new URL('http://'+info.proxy);
 const socket=net.connect({host:address.hostname,port:Number(address.port)});
 const closed=new Promise(resolve=>socket.once('close',resolve));
 socket.setTimeout(5000,()=>socket.destroy(new Error('Local TLS fixture socket timeout')));
 let secure;
 try{
  await new Promise((resolve,reject)=>{socket.once('connect',resolve);socket.once('error',reject);});
  const connected=new Promise((resolve,reject)=>{
   let text='';
   const finish=(error)=>{socket.off('data',onData);socket.off('error',onError);socket.off('close',onClose);error?reject(error):resolve();};
   const onError=error=>finish(error);
   const onClose=()=>finish(new Error('Loopback proxy closed before the CONNECT response'));
   const onData=chunk=>{text+=chunk.toString('ascii');if(text.length>16384)return finish(new Error('CONNECT response too large'));if(text.includes('\r\n\r\n'))finish(/^HTTP\/1\.[01] 200 /.test(text)?undefined:new Error('Loopback proxy rejected CONNECT'));};
   socket.on('data',onData);socket.once('error',onError);socket.once('close',onClose);
  });
  socket.write('CONNECT localhost:443 HTTP/1.1\r\nHost: localhost:443\r\n\r\n');
  await connected;
  secure=tls.connect({socket,servername:'localhost',ca:[]});
  const secureClosed=new Promise(resolve=>secure.once('close',resolve));
  const rejected=await new Promise((resolve,reject)=>{secure.once('secureConnect',()=>reject(new Error('The empty client trust store accepted the test CA')));secure.once('error',resolve);secure.once('close',()=>reject(new Error('TLS closed without a client verification result')));});
  assert.ok(rejected instanceof Error);
  assert.ok(['UNABLE_TO_VERIFY_LEAF_SIGNATURE','SELF_SIGNED_CERT_IN_CHAIN','DEPTH_ZERO_SELF_SIGNED_CERT','UNABLE_TO_GET_ISSUER_CERT_LOCALLY'].includes(rejected.code),'The client must actually reject certificate verification');
  secure.destroy();await secureClosed;
  const deadline=Date.now()+2000;let packet;
  do{packet=await worker.flows();if(packet.interceptionFailures?.length)break;await new Promise(resolve=>setTimeout(resolve,10));}while(Date.now()<deadline);
  assert.equal(packet.flows?.length??0,0,'TLS rejection must not become a fabricated HTTP flow');
  assert.equal(packet.interceptionFailures?.length,1);
  const diagnostic=packet.interceptionFailures[0];
  assert.equal(diagnostic.host,'localhost:443');assert.equal(diagnostic.scenarioId,'package-tls-failure');assert.equal(diagnostic.attribution,'failure_time_only');assert.equal(diagnostic.count,1);
  // A client may close without transmitting a certificate alert. Preserve the
  // server's unknown-cause classification instead of inferring its local error.
  assert.ok(['handshake_failed','certificate_rejected'].includes(diagnostic.reason));
  assert.deepEqual(await readArchive(),[diagnostic]);
  return{reason:diagnostic.reason,attribution:diagnostic.attribution,groups:1,count:1,httpFlows:0,archiveMatches:true,clientErrorCode:rejected.code};
 }finally{secure?.destroy();socket.destroy();await closed;}
}
