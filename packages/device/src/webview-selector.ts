import {z} from 'zod';

const text=z.union([z.string().max(4000),z.object({source:z.string().max(1000),flags:z.string().regex(/^[imsu]*$/)}).strict().superRefine((value,ctx)=>{try{new RegExp(value.source,value.flags);}catch{ctx.addIssue({code:'custom',message:'Invalid DOM text pattern'});}})]);
export const WebViewSelector=z.union([z.string().min(1).max(1000),z.object({steps:z.array(z.discriminatedUnion('kind',[
 z.object({kind:z.literal('css'),value:z.string().min(1).max(1000)}).strict(),
 z.object({kind:z.literal('text'),value:text,exact:z.boolean(),smallest:z.boolean()}).strict(),
 z.object({kind:z.literal('role'),role:z.string().regex(/^[a-z][a-z0-9-]*$/),name:text.optional(),exact:z.boolean(),includeHidden:z.boolean()}).strict(),
 z.object({kind:z.literal('label'),name:text,exact:z.boolean()}).strict(),
 z.object({kind:z.literal('nth'),index:z.number().int().min(-1).max(100000)}).strict(),
])).min(1).max(16)}).strict().refine(value=>value.steps[0]?.kind==='css','DOM queries start with a CSS scope')]).refine(value=>JSON.stringify(value).length<=16384,'DOM query exceeds 16 KiB');
export type WebViewSelector=z.infer<typeof WebViewSelector>;

/** Self-contained browser function, injected into all three native DOM transports. */
export function resolveWebViewSelector(root:Document|ShadowRoot|Element,selector:WebViewSelector,accessibility:{getRole(e:Element):string|null;computeAccessibleName(e:Element):string;isInaccessible(e:Element):boolean}):Element[]{
 const steps=typeof selector==='string'?[{kind:'css' as const,value:selector}]:selector.steps;
 let matches:Element[]=[];
 for(const step of steps){
  if(step.kind==='css'){
   const scopes:typeof root[]=matches.length?matches:[root];
   if(step!==steps[0]&&!matches.length)return [];
   matches=[...new Set(scopes.flatMap(scope=>Array.from(scope.querySelectorAll(step.value))))];
   matches.sort((a,b)=>a===b?0:a.compareDocumentPosition(b)&4?-1:1);
  }else if(step.kind==='nth'){const e=matches[step.index===-1?matches.length-1:step.index];matches=e?[e]:[];}
  else if(step.kind==='role'||step.kind==='label'){
   const matchesName=(actual:string)=>{const name=step.name;if(name===undefined)return true;const normalize=(s:string)=>s.replace(/\s+/g,' ').trim();return typeof name==='string'?(step.exact?normalize(actual)===normalize(name):normalize(actual).includes(normalize(name))):new RegExp(name.source,name.flags).test(actual);};
   const labels=(e:Element):string[]=>{
    const scope=e.getRootNode() as Document|ShadowRoot,ids=(e.getAttribute('aria-labelledby')??'').trim().split(/\s+/).filter(Boolean);
    const references=[...new Set(ids.map(id=>scope.getElementById(id)).filter((label):label is HTMLElement=>label!==null))];
    if(references.length)return references.map(label=>label.innerText||label.textContent||'');
    const aria=e.getAttribute('aria-label');if(aria?.trim())return[aria];
    if(!['BUTTON','METER','OUTPUT','PROGRESS','SELECT','TEXTAREA','INPUT'].includes(e.tagName)||e.tagName==='INPUT'&&(e as HTMLInputElement).type==='hidden')return[];
    return Array.from((e as HTMLInputElement).labels??[],label=>label.innerText||label.textContent||'');
   };
   matches=matches.filter(e=>step.kind==='role'?accessibility.getRole(e)===step.role&&(step.includeHidden||!accessibility.isInaccessible(e))&&matchesName(accessibility.computeAccessibleName(e)):labels(e).some(matchesName));
  }else{
   const normalize=(value:string)=>value.replace(/\s+/g,' ').trim();
   const test=(e:Element)=>{
    if(['SCRIPT','STYLE','NOSCRIPT','TEMPLATE'].includes(e.tagName))return false;
    const value=normalize((e as HTMLElement).innerText||e.textContent||'');
    return typeof step.value==='string'?(step.exact?value===normalize(step.value):value.includes(normalize(step.value))):new RegExp(step.value.source,step.value.flags).test(value);
   };
   matches=matches.filter(e=>test(e)&&(!step.smallest||!Array.from(e.querySelectorAll('*')).some(test)));
  }
 }
 return matches;
}
