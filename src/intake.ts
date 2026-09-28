import {parseCsv,parseXlsx} from './tabular-intake.js';
import { readFile } from 'node:fs/promises';
import path from 'node:path';
import { unzipSync, strFromU8 } from 'fflate';
import { XMLParser } from 'fast-xml-parser';
import { bytesHash } from './store.js';
import type { SourceDocument, SourceTopic } from './contracts.js';

export async function readSource(file: string): Promise<SourceDocument> {
  const data = await readFile(file);
  return parseSource(path.basename(file), data);
}
export function parseSource(name: string, bytes: Uint8Array): SourceDocument {
  if (bytes.byteLength > 30 * 1024 * 1024) throw new Error('Source exceeds 30 MB');
  const document: SourceDocument = { name, hash: bytesHash(bytes), topics: [], images: {} };
  const extension=path.extname(name).toLowerCase();
  if(extension==='.xlsx'){parseXlsx(document,bytes);return document;}
  if(extension==='.docx'){parseDocx(document,bytes);return document;}
  if(extension!=='.xmind'){
    if(!['.md','.txt','.csv'].includes(extension))throw new Error('不支持此需求文件格式；请选择 XMind、XLSX、CSV、Markdown 或 TXT');
    let text:string;try{text=new TextDecoder('utf-8',{fatal:true}).decode(bytes);}catch{throw new Error('文本文件不是有效的 UTF-8，请先转换编码');}
    if(text.includes('\u0000')||text.startsWith('PK\u0003\u0004'))throw new Error('不能将二进制文件作为文本需求导入');
    if(extension==='.csv')parseCsv(document,text);else document.topics.push({id:'text',text,path:[name]});
    return document;
  }
  let inflated = 0;
  const files = unzipSync(bytes, { filter: info => {
    if (info.originalSize > 30 * 1024 * 1024 || (inflated += info.originalSize) > 80 * 1024 * 1024) throw new Error('XMind decompressed size limit');
    return true;
  } });
  const visit = (topic: any, ancestry: string[], sheet: string, xml = false) => {
    const title = String(topic.title ?? ''); const topicId = String(topic.id || `topic_${document.topics.length}`);
    const image = topic.image?.src ?? topic['xhtml:img']?.['xhtml:src'];
    const notes = topic.notes?.plain?.content ?? topic.notes?.plain ?? topic.notes?.['rich']?.['text'];
    const entry: SourceTopic = { id: `${sheet}:${topicId}`, text: title, path: [...ancestry, title] };
    if (typeof notes === 'string') entry.notes = notes;
    if (typeof image === 'string') entry.image = image;
    document.topics.push(entry);
    if (xml) {
      const groups = topic.children?.topics;
      for (const g of Array.isArray(groups) ? groups : groups ? [groups] : [])
        for (const child of Array.isArray(g.topic) ? g.topic : g.topic ? [g.topic] : []) visit(child, entry.path, sheet, true);
    } else for (const children of Object.values(topic.children ?? {}))
      if (Array.isArray(children)) for (const child of children) visit(child, entry.path, sheet);
  };
  if (files['content.json']) {
    const sheets = JSON.parse(strFromU8(files['content.json']));
    if (!Array.isArray(sheets)) throw new Error('Unsupported XMind JSON');
    for (const [i, sheet] of sheets.entries()) if (sheet.rootTopic) visit(sheet.rootTopic, [sheet.title ?? `Sheet ${i + 1}`], String(sheet.id ?? i));
  } else if (files['content.xml']) {
    const parsed = new XMLParser({ ignoreAttributes: false, attributeNamePrefix: '', processEntities: false }).parse(strFromU8(files['content.xml']));
    const sheets = parsed['xmap-content']?.sheet;
    for (const [i, sheet] of (Array.isArray(sheets) ? sheets : sheets ? [sheets] : []).entries()) if (sheet.topic) visit(sheet.topic, [sheet.title ?? `Sheet ${i + 1}`], String(sheet.id ?? i), true);
  } else throw new Error('XMind contains neither content.json nor content.xml');
  for (const [file, data] of Object.entries(files)) {
    if (file.startsWith('resources/') && /\.(png|jpe?g|webp)$/i.test(file)) document.images[file] = Buffer.from(data).toString('base64');
  }
  if (!document.topics.length) throw new Error('XMind contained no topics');
  return document;
}

function parseDocx(document:SourceDocument,bytes:Uint8Array){
 let size=0;
 const files=unzipSync(bytes,{filter:entry=>{if(entry.originalSize>30*1024*1024||(size+=entry.originalSize)>80*1024*1024)throw Error('Word 解压后超过限制');return true;}});
 if(!files['word/document.xml'])throw Error('缺少 Word 正文');
 const parser=new XMLParser({ignoreAttributes:false,attributeNamePrefix:'',processEntities:false,preserveOrder:true,trimValues:false,parseTagValue:false});
 const data=parser.parse(strFromU8(files['word/document.xml']));
 const decodeText=(text:string)=>text.replace(/&(#x[0-9a-f]+|#[0-9]+|amp|lt|gt|quot|apos);/gi,(whole,part:string)=>{const common:Record<string,string>={amp:'&',lt:'<',gt:'>',quot:'"',apos:"'"};if(common[part])return common[part]!;const code=part.startsWith('#x')?parseInt(part.slice(2),16):parseInt(part.slice(1),10);return Number.isInteger(code)&&code>0&&code<=0x10ffff?String.fromCodePoint(code):whole;});
 const headings:string[]=[];
 const styleLevels=new Map<string,number>();
 if(files['word/styles.xml']){const styles=new XMLParser({ignoreAttributes:false,attributeNamePrefix:'',processEntities:false}).parse(strFromU8(files['word/styles.xml']));const raw=styles['w:styles']?.['w:style']??[];for(const style of Array.isArray(raw)?raw:[raw]){const level=Number(style['w:pPr']?.['w:outlineLvl']?.['w:val']);if(Number.isInteger(level)&&level>=0&&level<9)styleLevels.set(String(style['w:styleId']),level);}}
 const attribute=(nodes:any[],tag:string):string|undefined=>{for(const node of nodes){if(node[tag])return node[':@']?.['w:val'];for(const child of Object.values(node))if(Array.isArray(child)){const result=attribute(child,tag);if(result!==undefined)return result;}}return undefined;};
 const relationships=files['word/_rels/document.xml.rels']?new XMLParser({ignoreAttributes:false,attributeNamePrefix:'',processEntities:false}).parse(strFromU8(files['word/_rels/document.xml.rels'])):undefined;
 const raw=relationships?.Relationships?.Relationship??[],links=new Map<string,string>();
 for(const rel of Array.isArray(raw)?raw:[raw]){
  if(rel.TargetMode==='External'||typeof rel.Target!=='string')continue;
  const file=path.posix.normalize('word/'+rel.Target);
  if(file.startsWith('word/media/')&&/\.(png|jpe?g|webp)$/i.test(file)&&files[file]){links.set(rel.Id,file);document.images[file]=Buffer.from(files[file]!).toString('base64');}
 }
 const values=(node:any,key:string):string[]=>Array.isArray(node)?node.flatMap(n=>values(n,key)):node&&typeof node==='object'?Object.entries(node).flatMap(([k,v])=>k===key?[typeof v==='string'?v:String(v)]:values(v,key)):[];
 const visit=(nodes:any[],ancestry:string[])=>{for(const node of nodes){
  if(node['w:p']){
   const content=node['w:p'],text=decodeText(values(content,'#text').join('')),images=values(content,'r:embed').flatMap(k=>links.has(k)?[links.get(k)!]:[]);
   if(text.trim()||images.length){const base={id:'paragraph_'+document.topics.length,text:text.trim(),path:[ancestry[0]!,...headings,...ancestry.slice(1),text.trim().slice(0,100)||'参考图片']};document.topics.push({...base,...(images[0]?{image:images[0]}:{})});for(const image of images.slice(1))document.topics.push({id:'image_'+document.topics.length,text:'参考图片',path:base.path,image});const style=attribute(content,'w:pStyle'),explicit=attribute(content,'w:outlineLvl');const level=explicit===undefined?styleLevels.get(style??''):Number(explicit);if(level!==undefined&&Number.isInteger(level)&&level>=0&&level<9){headings.splice(level);headings[level]=text.trim();}}
  }else for(const [key,value] of Object.entries(node))if(Array.isArray(value))visit(value,key==='w:tbl'?[...ancestry,'表格']:key==='w:tr'?[...ancestry,'行']:ancestry);
 }};
 visit(data,[document.name]);if(!document.topics.length)throw Error('Word 正文没有可读取的文字或图片');
}
