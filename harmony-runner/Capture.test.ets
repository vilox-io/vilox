import { describe, it } from '@ohos/hypium';
import { abilityDelegatorRegistry, Driver } from '@kit.TestKit';
import socket from '@ohos.net.socket';
import fs from '@ohos.file.fs';
import { BusinessError } from '@kit.BasicServicesKit';
import { BUILD_ID, BUNDLE_ID } from './BuildIdentity';

/** First-party, read-only screen source. No input, permissions or system settings. */
export default function captureTest(): void {
 describe('ViloxScreen', () => {
  it('serve', 0, async () => {
   const delegator = abilityDelegatorRegistry.getAbilityDelegator();
   const args = abilityDelegatorRegistry.getArguments().parameters;
   const reference = args['-s viloxRef'];
   const token = args['-s token'];
   const limit = Number(args['-s maxFrames'] || '10000');
   if (!/^[a-f0-9]{32}$/.test(reference) || !/^[a-f0-9]{64}$/.test(token) || !Number.isInteger(limit) || limit < 1 || limit > 10000) {
    throw new Error('Invalid Vilox capture request');
   }
   const driver = Driver.create();
   if (!driver) { throw new Error('Official TestKit Driver did not initialize'); }
   if (args['-s targetBundle'] && args['-s targetAbility'] && args['-s targetModule']) {
    await delegator.startAbility({bundleName:args['-s targetBundle'],abilityName:args['-s targetAbility'],moduleName:args['-s targetModule']});
   }
   const server = socket.constructTCPSocketServerInstance();
   const clients: socket.TCPSocketConnection[] = [];
   const file = delegator.getAppContext().cacheDir + '/vilox-screen-' + reference + '.png';
   let finish: () => void = () => {};
   const done = new Promise<void>((resolve: () => void) => { finish = resolve; });
   let active = false;
   let stopping = false;
   let frames = 0;
   let capture: Promise<void> = Promise.resolve();
   let failure: string = '';
   let stage: string = 'listen';
   const timer = setTimeout(() => { stopping = true; finish(); }, 1800000);
   const readyTimer = setTimeout(() => { if (!active) { stopping = true; finish(); } }, 15000);
   server.on('error', () => { failure = 'Capture listener failed'; stopping = true; finish(); });
   server.on('connect', (client: socket.TCPSocketConnection) => {
    clients.push(client);
    if (clients.length > 2 || active || stopping) { void client.close(); return; }
    let received = '';
    let verified = false;
    let requested = 0;
    const authTimer = setTimeout(() => { if (!verified) { void client.close(); } }, 3000);
    client.on('close', () => { clearTimeout(authTimer); if (verified) { stopping = true; finish(); } });
    client.on('error', () => { clearTimeout(authTimer); if (verified) { stopping = true; finish(); } });
    client.on('message', (message: socket.SocketMessageInfo) => {
     const bytes = new Uint8Array(message.message);
     for (let index = 0; index < bytes.length; index++) { received += String.fromCharCode(bytes[index]); }
     if (verified) {
      if (received.length > 512) { void client.close(); return; }
      let end = received.indexOf('\n');
      while (end >= 0) {
       const command = received.slice(0, end).match(/^FRESH ([1-9][0-9]{0,9})$/);
       const ticket = command ? Number(command[1]) : 0;
       if (!Number.isInteger(ticket) || ticket <= requested || ticket > 0xffffffff) { void client.close(); return; }
       requested = ticket; received = received.slice(end + 1); end = received.indexOf('\n');
      }
      return;
     }
     if (received.length > 64 || !token.startsWith(received)) { void client.close(); return; }
     if (received.length !== 64) { return; }
     verified = true; active = true; received = ''; clearTimeout(authTimer); clearTimeout(readyTimer);
     capture = (async () => {
      try {
       await client.send({data:'VILOX_SCREEN_1\n'});
       while (!stopping && frames < limit) {
        // Bind the request before native acquisition. An in-flight older frame
        // cannot satisfy a request that arrived during its capture.
        const ticket = requested;
        stage = 'capture';
        if (fs.accessSync(file)) { fs.unlinkSync(file); }
        if (!await driver.screenCap(file)) { throw new Error('Official screenshot rejected'); }
        stage = 'read';
        const size = fs.statSync(file).size;
        if (size < 24 || size > 16777216) { throw new Error('Frame exceeds byte budget'); }
        const buffer = new ArrayBuffer(size + 8);
        const view = new DataView(buffer); view.setUint32(0, size + 4, false); view.setUint32(4, ticket, false);
        const handle = fs.openSync(file, fs.OpenMode.READ_ONLY);
        try {
         const bytes = new ArrayBuffer(size); const count = fs.readSync(handle.fd, bytes);
         if (count !== size) { throw new Error('Incomplete screenshot read'); }
         new Uint8Array(buffer, 8).set(new Uint8Array(bytes));
        } finally { fs.closeSync(handle); fs.unlinkSync(file); }
        if (stopping) { break; }
        stage = 'send';
        await client.send({data:buffer}); frames++;
        if (!stopping && frames < limit) {
         await new Promise<void>((resolve: () => void) => { setTimeout(resolve, 100); });
        }
       }
      } catch (error) {
       if (!stopping) {
        const nativeError = error as BusinessError;
        failure = 'Native capture failed';
        await delegator.print('VILOX_SCREEN_FAILED ' + JSON.stringify({reference:reference,stage:stage,code:Number(nativeError.code) || 0,message:String(nativeError.message).slice(0,512)}));
       }
      }
      finally { stopping = true; finish(); }
     })();
    });
   });
   try {
    await server.listen({address:'127.0.0.1',port:0});
    const address = await server.getLocalAddress();
    await delegator.print('VILOX_SCREEN_READY ' + JSON.stringify({reference:reference,port:address.port,buildId:BUILD_ID,bundleId:BUNDLE_ID,protocol:1}));
    await done; stopping = true; await capture;
   } finally {
    clearTimeout(timer); clearTimeout(readyTimer); stopping = true;
    await Promise.all(clients.map(async (client: socket.TCPSocketConnection) => { try { await client.close(); } catch (_) {} }));
    await server.close();
    if (fs.accessSync(file)) { fs.unlinkSync(file); }
    await delegator.print('VILOX_SCREEN_CLOSED ' + JSON.stringify({reference:reference,frames:frames,filesRemoved:!fs.accessSync(file)}));
   }
   if (failure) { throw new Error(failure); }
  });
 });
}
