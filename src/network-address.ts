import {execFile} from 'node:child_process';
import {networkInterfaces,type NetworkInterfaceInfo} from 'node:os';
import {promisify} from 'node:util';
import {isIP} from 'node:net';
import {z} from 'zod';
import {ProxyClientIpSchema} from '@vilox/wright/project';

const exec=promisify(execFile);
export const ProxyAddressInputSchema=z.object({
  port:z.number().int().min(1).max(65535).default(8899),
  interface:z.string().min(1).max(120).regex(/^[\w.:-]+$/).optional(),
  clientIp:ProxyClientIpSchema.optional(),
}).strict();
type AddressInput=z.input<typeof ProxyAddressInputSchema>;
type Candidate={interface:string;host:string;address:string};
export interface ProxyAddresses {
  bindHost:'0.0.0.0';
  status:'ready'|'ambiguous'|'unavailable';
  candidates:Candidate[];
  selected?:Candidate;
  reason?:string;
}
const excludedInterface=/^(?:lo\d*|utun\d*|tun\d*|tap\d*|wg\d*|tailscale\d*|docker\d*|veth.*|br-.*|virbr.*|vmnet.*|vboxnet.*|bridge\d*)$/i;
function usable(address:string){
  if(isIP(address)!==4)return false;
  const [a=0,b=0]=address.split('.').map(Number);
  return a>0&&a!==127&&a<224&&!(a===169&&b===254);
}
const ipv4=(address:string)=>address.split('.').reduce((value,part)=>(value<<8)|Number(part),0)>>>0;

/** Select from a fresh OS snapshot. Never persist a DHCP address as configuration. */
export function selectProxyAddresses(input:AddressInput,interfaces:Record<string,NetworkInterfaceInfo[]|undefined>,defaultInterface?:string):ProxyAddresses {
  const options=ProxyAddressInputSchema.parse(input),entries:{candidate:Candidate;netmask:string}[]=[];
  for(const [name,addresses] of Object.entries(interfaces)){
    if(options.interface?name!==options.interface:excludedInterface.test(name))continue;
    for(const entry of addresses??[]){
      if(entry.family!=='IPv4'||entry.internal||!usable(entry.address))continue;
      if(entries.some(value=>value.candidate.interface===name&&value.candidate.host===entry.address))continue;
      entries.push({candidate:{interface:name,host:entry.address,address:`${entry.address}:${options.port}`},netmask:entry.netmask});
    }
  }
  const candidates=entries.map(entry=>entry.candidate).sort((a,b)=>a.interface.localeCompare(b.interface)||a.host.localeCompare(b.host));
  let choices=entries;
  if(options.clientIp){
    const peer=ipv4(options.clientIp),sameSubnet=choices.filter(entry=>isIP(entry.netmask)===4&&(ipv4(entry.candidate.host)&ipv4(entry.netmask))===(peer&ipv4(entry.netmask)));
    if(sameSubnet.length)choices=sameSubnet;
  }
  if(choices.length>1&&defaultInterface){const routed=choices.filter(entry=>entry.candidate.interface===defaultInterface);if(routed.length)choices=routed;}
  if(choices.length===1)return{bindHost:'0.0.0.0',status:'ready',candidates,selected:choices[0]!.candidate};
  return{bindHost:'0.0.0.0',status:candidates.length?'ambiguous':'unavailable',candidates,reason:candidates.length?'Multiple LAN addresses are available; select a network interface.':options.interface?'The selected interface has no usable LAN IPv4 address.':'No usable LAN IPv4 address is available.'};
}

export async function localProxyAddresses(input:AddressInput={}):Promise<ProxyAddresses>{
  let defaultInterface:string|undefined;
  if(process.platform==='darwin'){
    try{const {stdout}=await exec('/sbin/route',['-n','get','default'],{timeout:1500,maxBuffer:16*1024});defaultInterface=/^\s*interface:\s*(\S+)\s*$/m.exec(stdout)?.[1];}catch{/* The interface snapshot must still prove a unique address. */}
  }
  return selectProxyAddresses(input,networkInterfaces(),defaultInterface);
}

export async function automaticProxyAddress(port:number,networkInterface?:string,clientIp?:string){
  const value=await localProxyAddresses({port,interface:networkInterface,clientIp});
  if(!value.selected)throw new Error(value.reason);
  return value.selected.address;
}
