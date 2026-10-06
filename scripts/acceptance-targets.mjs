import assert from 'node:assert/strict';
import {isIP} from 'node:net';
import {networkInterfaces} from 'node:os';

export function acceptanceTargets(values) {
 const kind=values.kind??'simulator';
 assert.ok(['physical','simulator'].includes(kind),'--kind must be physical or simulator');
 const targets=(values.target??[]).map(value=>{
  const split=value.indexOf('=');
  assert.ok(split>0&&split<value.length-1,'Use --target platform=ID');
  return{platform:value.slice(0,split),id:value.slice(split+1),kind};
 });
 assert.deepEqual(targets.map(target=>target.platform).sort(),['android','harmony','ios'],'Provide exactly one explicit target for each platform');
 assert.ok(targets.every(target=>!target.id.startsWith('-')),'Each platform needs an explicit device ID');
 return targets;
}

export function assertReadyTargets(inventory,targets) {
 for(const target of targets)assert.ok(inventory.some(device=>device.id===target.id&&device.platform===target.platform&&device.kind===target.kind&&device.status==='device'),`Target must be the specified ready ${target.kind}: ${target.platform}=${target.id}`);
}

export function iosProxyHost(values,targets) {
 if(targets.find(target=>target.platform==='ios').kind==='simulator'){
  assert.equal(values['ios-proxy-host'],undefined,'Simulator networking uses the host loopback proxy');
  return '127.0.0.1';
 }
 const host=values['ios-proxy-host'];
 assert.ok(isIP(host??'')===4&&Object.values(networkInterfaces()).flat().some(address=>address?.address===host&&!address.internal),'Physical iOS needs --ios-proxy-host with an IPv4 address on this computer, reachable from the iPhone');
 return host;
}
