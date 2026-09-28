import {randomUUID} from 'node:crypto';
import {parseExactJSON} from '../dist/exact-json.js';

// Preserve fixture int64s; freeze new synthetic identities for this execution only.
export function isolateCompiledCase(text) {
 const c=parseExactJSON(text),markers=new Map();
 for(const value of c.testMarkers??[]){if(typeof value!=='string'||!value)throw Error('Invalid compiler test marker');markers.set(value,'mtest-'+randomUUID());}
 for(const check of c.checks??[]){const value=check.eventFilters?.['/ad_cb'];if(typeof value==='string'&&value)markers.set(value,'mtest-'+randomUUID());}
 if(!markers.size)throw Error('No explicit ad_cb binding: independent event acknowledgement needs a reviewed adapter');
 const identities=new Set();
 function collect(value){if(!value||typeof value!=='object')return;for(const [key,child] of Object.entries(value)){if(key==='ad_cb'&&typeof child==='string')identities.add(child);collect(child);}}
 collect(c.rules);
 for(const marker of markers.keys())if(!identities.has(marker))throw Error('Event identity is not bound to fixture ad_cb');
 function replace(value){
  if(typeof value==='string'){
   if(markers.has(value))return markers.get(value);
   // Legacy helper derives request_id from the same synthetic identity.
   if(value.startsWith('business_card-')&&markers.has(value.slice(14)))return 'business_card-'+markers.get(value.slice(14));
   return value;
  }
  if(Array.isArray(value))return value.map(replace);
  if(value&&typeof value==='object')return Object.fromEntries(Object.entries(value).map(([key,child])=>[key,replace(child)]));
  return value;
 }
 const result={...c,rules:replace(c.rules),checks:replace(c.checks)};
 result.ackRules=[...markers.values()].flatMap((marker,index)=>['/cm/api/fees/wise','/cm/api/conversion/mobile/v2'].map((path,channel)=>({id:`event-ack-${index}-${channel}`,host:'cm.bilibili.com',path,method:'POST',protocol:'json',mode:'event_ack',marker,body:{code:0},required:false})));
 return result;
}
