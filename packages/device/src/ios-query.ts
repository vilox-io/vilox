import {roleFor} from './roles.js';
import type {Selector} from './locator.js';

type Call=(method:string,route:string,body?:unknown)=>Promise<any>;
const quote=(s:string)=>JSON.stringify(s);
/** Query XCTest's descendants, independently of the depth-limited source tree.
 * Predicates are conservative supersets; exact raw attributes are checked separately.
 * Any truncation, missing scope or ambiguous scope leaves absence unproven. */
export async function iosAbsent(call:Call,selector:Selector):Promise<boolean>{
 const deadline=performance.now()+5000;
 const query=async(s:Omit<Selector,'within'>,scope?:string):Promise<string[]|undefined>=>{
  if(performance.now()>=deadline)return undefined;
  const terms:string[]=[];
  if(s.resourceId)terms.push(`name == ${quote(s.resourceId)}`);
  if(s.description)terms.push(`label == ${quote(s.description)}`);
  if(s.className)terms.push(`type == ${quote('XCUIElementType'+s.className.replace(/^XCUIElementType/,''))}`);
  if(s.text)terms.push(`(label == ${quote(s.text)} OR value != nil)`);
  const candidates=await call('POST',scope?`/element/${encodeURIComponent(scope)}/elements`:'/elements',{using:'predicate string',value:terms.join(' AND ')||'TRUEPREDICATE'});
  if(!Array.isArray(candidates))throw Error('Invalid XCTest query response');
  if(candidates.length>128)return undefined;
  const matches:string[]=[];
  for(const candidate of candidates){
   if(performance.now()>=deadline)return undefined;
   const uuid=candidate['element-6066-11e4-a52e-4f735466cecf']??candidate.ELEMENT;
   if(typeof uuid!=='string')throw Error('Missing XCTest query identity');
   let raw:any,secureIdentityFallback=false;
   try{raw=await call('GET',`/mtest/element/${encodeURIComponent(uuid)}/value`);}
   catch{
    // The native endpoint deliberately refuses secure values. Its standard name
    // endpoint still identifies the native type without exposing a value.
    const nativeType=await call('GET',`/element/${encodeURIComponent(uuid)}/name`).catch(()=>undefined);
    if(typeof nativeType!=='string'||nativeType.replace(/^XCUIElementType/,'')!=='SecureTextField')return undefined;
    secureIdentityFallback=true;raw={type:nativeType,identifier:'',label:'',value:null,password:true};
   }
   // Older runners do not expose the complete identity: never assume an empty result.
   if(typeof raw.type!=='string'||typeof raw.identifier!=='string'||typeof raw.label!=='string')return undefined;
   const type=raw.type.replace(/^XCUIElementType/,'');
   const password=type==='SecureTextField'||raw.password===true||raw.isPassword===true;
   const values={resourceId:raw.identifier,description:password?'':raw.label,className:type,role:roleFor('ios',raw.type),text:password?'':String(type==='StaticText'?raw.label:raw.value??'')};
   if(secureIdentityFallback&&Object.entries(s).some(([key,value])=>value!==undefined&&key!=='role'&&key!=='className'))return undefined;
   if(Object.entries(s).every(([key,value])=>value===undefined||values[key as keyof typeof values]===value))matches.push(uuid);
  }
  return matches;
 };
 const {within,...target}=selector;let scope:string|undefined;
 for(const parent of within?(Array.isArray(within)?within:[within]):[]){
  const matches=await query(parent,scope);if(matches?.length!==1)return false;scope=matches[0];
 }
 return (await query(target,scope))?.length===0;
}
