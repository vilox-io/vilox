import {isDeepStrictEqual} from 'node:util';
import type {Patch} from './contracts.js';
import {exactNumberLiteral} from './exact-json.js';
import {getField, pointerParts} from './scenarios.js';

export function captureFieldPatches(before:unknown, after:unknown, identities:{collection:string;field:string}[]):Patch[]{
  const hints:Patch[]=[];
  if(new Set(identities.map(i=>i.collection)).size!==identities.length)throw Error('同一列表只能选择一个身份字段');
  for(const identity of identities){
    pointerParts(identity.collection);pointerParts(identity.field);
    const found=getField(before,identity.collection);
    if(!Array.isArray(found.value)||!found.value.length)throw Error('卡片身份必须绑定抓包中的非空列表');
    const values=new Set<string>();
    for(const [index,item] of found.value.entries()){
      const match=getField(item,identity.field),value=match.value;
      if(!match.exists||!['string','boolean','number'].includes(typeof value)||(typeof value==='number'&&!Number.isSafeInteger(value)))throw Error('卡片身份需要精确的字符串、整数或布尔字段');
      const key=JSON.stringify(value);if(values.has(key))throw Error('卡片身份重复，无法唯一定位');values.add(key);
      const next=getField(after,identity.collection).value;
      if(!Array.isArray(next)||!isDeepStrictEqual(item,next[index])){
        hints.push({op:'test',path:identity.collection+'/'+index+identity.field,value,selector:{...identity,equals:value as string|number|boolean}});
        if(hints.length>256)throw Error('修改卡片超过字段补丁预算，请拆分规则');
      }
    }
  }
  const patches=documentFieldPatches(before,after,hints);
  const containsArray=(v:unknown):boolean=>Array.isArray(v)||(!!v&&typeof v==='object'&&Object.values(v).some(containsArray));
  for(const patch of patches){
    if(!patch.selector&&(containsArray(getField(before,patch.path).value)||containsArray(patch.value)))
      throw Error('列表字段修改需要先选择卡片身份；整体替换请明确选择替换整个响应');
  }
  if(patches.length>256)throw Error('字段修改超过 256 条，请拆分规则');
  return patches;
}

/** Reuse explicit card identities; never infer an identity from a field name or row number. */
export function documentFieldPatches(before: unknown, after: unknown, previous: Patch[]): Patch[] {
  const selectors = [...new Map(previous.flatMap(p => p.selector ? [[JSON.stringify([p.selector.collection,p.selector.field,p.selector.equals]),p.selector] as const] : [])).values()];
  const prefix = (a: string[], b: string[]) => a.length <= b.length && a.every((part, i) => part === b[i]);
  const object = (v: unknown): v is Record<string, unknown> => !!v && typeof v === 'object' && !Array.isArray(v);
  const pointer = (base: string, key: string) => base + '/' + key.replaceAll('~', '~0').replaceAll('/', '~1');
  const visit = (a: unknown, b: unknown, path: string): Patch[] => {
    if (isDeepStrictEqual(a, b)) return [];
    const parts = pointerParts(path);
    const related = selectors.filter(s => prefix(parts, pointerParts(s.collection)));
    if (!related.length) return fieldPatches(a, b, path);
    const here = related.filter(s => s.collection === path);
    if (here.length) {
      if (!Array.isArray(a) || !Array.isArray(b) || a.length !== b.length)
        throw Error('动态列表字段编辑不能增加、删除或替换整组卡片，请单独定义列表结构变更');
      return a.flatMap((old, index) => {
        const next = b[index];
        if (isDeepStrictEqual(old, next)) return [];
        const matches = here.filter(s => isDeepStrictEqual(getField(old, s.field), {exists:true, value:s.equals})
          && isDeepStrictEqual(getField(next, s.field), {exists:true, value:s.equals}));
        if (matches.length !== 1) throw Error('动态列表修改必须保留唯一卡片身份；不能改身份、重排或编辑未绑定的卡片');
        const selector = matches[0]!;
        const count = (list: unknown[]) => list.filter(item => isDeepStrictEqual(getField(item, selector.field), {exists:true, value:selector.equals})).length;
        if (count(a) !== 1 || count(b) !== 1) throw Error('卡片身份匹配到多条数据，不能确定修改目标');
        if (related.some(s => s.collection !== path)) throw Error('嵌套动态列表需要逐层身份绑定，当前不能降级成位置匹配');
        return fieldPatches(old, next, pointer(path, String(index))).map(p => ({...p, selector:structuredClone(selector)}));
      });
    }
    if (!object(a) || !object(b)) throw Error('不能替换包含动态卡片身份的上级字段');
    return [...new Set([...Object.keys(a), ...Object.keys(b)])].flatMap(key => {
      const child = pointer(path, key);
      if (!Object.hasOwn(a, key) || !Object.hasOwn(b, key)) {
        if (related.some(s => prefix(pointerParts(child), pointerParts(s.collection)))) throw Error('不能移除动态卡片的身份范围');
        return Object.hasOwn(a, key) ? [{op:'test', path:child, value:a[key]}, {op:'remove', path:child}] as Patch[] : [{op:'add', path:child, value:b[key]}] as Patch[];
      }
      return visit(a[key], b[key], child);
    });
  };
  return visit(before, after, '');
}

export function fieldPatches(before:unknown,after:unknown,path=''):Patch[]{
 if(isDeepStrictEqual(before,after))return [];
 const object=(v:unknown):v is Record<string,unknown>=>!!v&&typeof v==='object'&&!Array.isArray(v)&&exactNumberLiteral(v)===undefined;
 if(object(before)&&object(after))return [...new Set([...Object.keys(before),...Object.keys(after)])].flatMap(k=>{
  const field=path+'/'+k.replaceAll('~','~0').replaceAll('/','~1');
  if(!Object.hasOwn(after,k))return[{op:'test',path:field,value:before[k]},{op:'remove',path:field}] as Patch[];
  if(!Object.hasOwn(before,k))return[{op:'add',path:field,value:after[k]}] as Patch[];
  return fieldPatches(before[k],after[k],field);
 });
 if(!path)throw Error('PB 字段补丁不能替换整个消息');
 return[{op:'test',path,value:before},{op:'replace',path,value:after}];
}
