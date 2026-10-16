import {createConnection} from 'node:net';
import {XMLParser} from 'fast-xml-parser';
import {ActionRejectedError} from './errors.js';

// usbmuxd's public plist protocol. Only ListDevices is used here: no pairing,
// lockdown service, device connection, Runner or input is started by discovery.
function plistValue(node:any):any{
 const type=Object.keys(node).find(key=>key!==':@');if(!type)throw Error('Invalid usbmux plist');const children=node[type];
 if(type==='string'||type==='key'||type==='data')return children?.map((child:any)=>child['#text']??'').join('')??'';
 if(type==='integer'){const value=Number(children?.[0]?.['#text']);if(!Number.isSafeInteger(value))throw Error('Invalid usbmux integer');return value;}
 if(type==='true'||type==='false')return type==='true';
 if(type==='array')return children.map(plistValue);
 if(type==='dict'){const result:Record<string,unknown>=Object.create(null);if(children.length%2)throw Error('Invalid usbmux dictionary');for(let i=0;i<children.length;i+=2){if(!children[i].key)throw Error('Invalid usbmux key');const key=plistValue(children[i]);if(Object.hasOwn(result,key))throw Error('Duplicate usbmux key');result[key]=plistValue(children[i+1]);}return result;}
 throw Error('Unsupported usbmux plist value');
}
export function parseUsbmuxDevices(xml:string):any[]{
 const parsed=new XMLParser({preserveOrder:true,ignoreAttributes:false,parseTagValue:false,trimValues:true,processEntities:false}).parse(xml),plist=parsed.find((node:any)=>node.plist)?.plist;
 if(!Array.isArray(plist)||plist.length!==1)throw Error('Invalid usbmux response');const value=plistValue(plist[0]);if(!Array.isArray(value.DeviceList))throw Error('usbmux did not return its device inventory');return value.DeviceList;
}
export function usbmuxDevices(options:{socketPath?:string;timeoutMs?:number}={}):Promise<any[]>{
 const configured=options.socketPath??process.env.USBMUXD_SOCKET_ADDRESS??'/var/run/usbmuxd',socketPath=configured.replace(/^unix:/,'');if(!socketPath.startsWith('/'))return Promise.reject(new ActionRejectedError('Use the local authenticated usbmuxd Unix socket for Apple connections'));
 return new Promise((resolve,reject)=>{
  const socket=createConnection(socketPath),chunks:Buffer[]=[];let bytes=0,settled=false;const timer=setTimeout(()=>finish(new Error('usbmux inventory deadline reached')),options.timeoutMs??5000);
  function finish(error?:unknown,value?:any[]){if(settled)return;settled=true;clearTimeout(timer);socket.destroy();error?reject(error):resolve(value!);}
  socket.once('connect',()=>{const body=Buffer.from('<?xml version="1.0"?><plist version="1.0"><dict><key>MessageType</key><string>ListDevices</string><key>ClientVersionString</key><string>Vilox</string><key>ProgName</key><string>Vilox</string></dict></plist>'),header=Buffer.alloc(16);header.writeUInt32LE(body.length+16);header.writeUInt32LE(1,4);header.writeUInt32LE(8,8);header.writeUInt32LE(1,12);socket.write(Buffer.concat([header,body]));});
  socket.on('data',chunk=>{try{chunks.push(Buffer.from(chunk));bytes+=chunk.length;if(bytes>1024*1024)throw Error('usbmux inventory exceeds its bound');const raw=Buffer.concat(chunks);if(raw.length<16)return;const length=raw.readUInt32LE();if(length<16||length>1024*1024||raw.readUInt32LE(4)!==1||raw.readUInt32LE(8)!==8||raw.readUInt32LE(12)!==1)throw Error('usbmux frame identity differs');if(raw.length<length)return;if(raw.length!==length)throw Error('Unexpected usbmux trailing bytes');finish(undefined,parseUsbmuxDevices(raw.subarray(16).toString('utf8')));}catch(error){finish(error);}});
  socket.once('error',finish);socket.once('end',()=>{if(!settled)finish(new Error('usbmux inventory closed before its response'));});
 });
}
export function assertUsbmuxRoute(devices:any[],deviceId:string,transport:'usb'|'network'){
 const type=transport==='network'?'Network':'USB',matches=devices.filter(device=>device?.Properties?.SerialNumber===deviceId&&device.Properties.ConnectionType===type);
 if(matches.length!==1||!Number.isSafeInteger(matches[0]?.DeviceID??matches[0]?.Properties?.DeviceID))throw new ActionRejectedError('The exact iPhone has no unique '+type+' usbmux route; verify system pairing and network discovery before starting a Runner');
 return{deviceId,transport,usbmuxDeviceId:matches[0].DeviceID??matches[0].Properties.DeviceID};
}
