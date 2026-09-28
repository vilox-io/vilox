import path from 'node:path';
import {unzipSync,strFromU8} from 'fflate';
import {XMLParser} from 'fast-xml-parser';
import type {SourceDocument,SourceTopic} from './contracts.js';

const many=(value:any):any[]=>value===undefined?[]:Array.isArray(value)?value:[value];
const parser=new XMLParser({ignoreAttributes:false,attributeNamePrefix:'',parseTagValue:false,parseAttributeValue:false,trimValues:false,processEntities:true,htmlEntities:false});
function xml(files:Record<string,Uint8Array>,name:string){const bytes=files[name];if(!bytes)throw Error(`工作簿缺少 ${name}`);const text=strFromU8(bytes);if(/<!DOCTYPE|<!ENTITY/i.test(text))throw Error('不支持带外部实体的工作簿');return parser.parse(text);}
function rich(value:any):string{if(value===undefined)return '';if(typeof value==='string')return value;if(value.t!==undefined)return rich(value.t);if(value['#text']!==undefined)return String(value['#text']);return many(value.r).map(r=>rich(r.t)).join('');}
function relationships(files:Record<string,Uint8Array>,owner:string){
 const relPath=path.posix.join(path.posix.dirname(owner),'_rels',path.posix.basename(owner)+'.rels');
 if(!files[relPath])return new Map<string,{target:string;external:boolean}>();
 return new Map<string,{target:string;external:boolean}>(many(xml(files,relPath).Relationships?.Relationship).map(r=>[r.Id,{target:r.TargetMode==='External'?r.Target:path.posix.normalize(path.posix.join(path.posix.dirname(owner),r.Target)),external:r.TargetMode==='External'}]));
}
function col(index:number){let out='';for(let n=index+1;n>0;n=Math.floor((n-1)/26))out=String.fromCharCode(65+(n-1)%26)+out;return out;}
function topic(document:SourceDocument,sheet:string,row:number,cells:NonNullable<SourceTopic['cells']>,links:NonNullable<SourceTopic['links']>=[]){
 if(!cells.length&&!links.length)return;
 document.topics.push({id:`sheet:${encodeURIComponent(sheet)}:row:${row}`,path:[document.name,sheet,`第 ${row} 行`],locator:{sheet,row},cells,links,text:cells.map(c=>`${c.ref}: ${c.value}${c.formula!==undefined?' [公式，仅保留缓存值；未执行]':''}`).join('\n'),...(links.length?{notes:links.map(l=>`${l.ref}: ${l.target}`).join('\n')}:{})});
}
export function parseCsv(document:SourceDocument,text:string){
 text=text.replace(/^\uFEFF/,'');let cells:string[]=[],value='',quoted=false,closed=false,row=1;
 const flush=()=>{cells.push(value);const current=row++;topic(document,'CSV',current,cells.map((value,index)=>({ref:col(index)+current,value})).filter(c=>c.value!==''));cells=[];value='';closed=false;};
 for(let i=0;i<text.length;i++){
  const c=text[i]!;
  if(quoted){if(c==='"'){if(text[i+1]==='"'){value+='"';i++;}else{quoted=false;closed=true;}}else value+=c;continue;}
  if(c==='"'){if(value||closed)throw Error('CSV 引号位置无效');quoted=true;}
  else if(c===','){cells.push(value);value='';closed=false;}
  else if(c==='\n'||c==='\r'){if(c==='\r'&&text[i+1]==='\n')i++;flush();}
  else{if(closed)throw Error('CSV 闭合引号后存在无效字符');value+=c;}
 }
 if(quoted)throw Error('CSV 引号未闭合');if(cells.length||value||closed)flush();
}
export function parseXlsx(document:SourceDocument,bytes:Uint8Array){
 let size=0;const files=unzipSync(bytes,{filter:f=>{if(f.originalSize>30*1024*1024||(size+=f.originalSize)>80*1024*1024)throw Error('工作簿解压大小超限');return true;}});
 const book='xl/workbook.xml',rels=relationships(files,book),shared=files['xl/sharedStrings.xml']?many(xml(files,'xl/sharedStrings.xml').sst?.si).map(rich):[];
 const sheets=many(xml(files,book).workbook?.sheets?.sheet);
 for(const sheet of sheets){
  const relation=rels.get(sheet['r:id']);if(!relation||relation.external)throw Error('工作表关系无效');
  const owner=relation.target,root=xml(files,owner).worksheet,sheetRels=relationships(files,owner),name=String(sheet.name);
  if(!root)throw Error('工作表内容无效');
  const links=many(root.hyperlinks?.hyperlink).map(link=>({ref:String(link.ref),target:link['r:id']?sheetRels.get(link['r:id'])?.target:link.location}));
  if(links.some(link=>typeof link.target!=='string'))throw Error('工作表超链接关系缺失');
  for(const row of many(root.sheetData?.row)){
   const rowNumber=Number(row.r);if(!Number.isSafeInteger(rowNumber)||rowNumber<1)throw Error('工作表行号无效');
   const cells=many(row.c).map(cell=>{
    let value=cell.t==='inlineStr'?rich(cell.is):cell.t==='s'?(cell.v===undefined?'':/^\d+$/.test(String(cell.v))?shared[Number(cell.v)]:undefined):rich(cell.v);
    if(value===undefined)throw Error('工作表共享文本索引无效');
    return{ref:String(cell.r),value,kind:cell.t??'n',...(cell.f!==undefined?{formula:rich(cell.f)}:{})};
   }).filter(cell=>cell.value!==''||cell.formula!==undefined);
   topic(document,name,rowNumber,cells,links.filter(link=>Number(/\d+$/.exec(link.ref.split(':')[0]!)?.[0])===rowNumber) as NonNullable<SourceTopic['links']>);
  }
  // Anchored embedded images are source evidence, never an approved comparison baseline.
  for(const drawing of many(root.drawing)){
   const drawingRel=sheetRels.get(drawing['r:id']);if(!drawingRel||drawingRel.external)throw Error('工作表图片关系无效');
   const drawingRoot=xml(files,drawingRel.target)['xdr:wsDr'],drawingRels=relationships(files,drawingRel.target);
   for(const anchor of [...many(drawingRoot?.['xdr:twoCellAnchor']),...many(drawingRoot?.['xdr:oneCellAnchor'])]){
    const embed=anchor['xdr:pic']?.['xdr:blipFill']?.['a:blip']?.['r:embed'];if(!embed)continue;
    const media=drawingRels.get(embed);if(!media||media.external||!files[media.target])throw Error('工作表内嵌图片缺失');
    if(!/\.(png|jpe?g|webp)$/i.test(media.target))continue;
    const row=Number(anchor['xdr:from']?.['xdr:row'])+1;if(!Number.isSafeInteger(row)||row<1)throw Error('工作表图片定位无效');
    document.images[media.target]=Buffer.from(files[media.target]!).toString('base64');
    document.topics.push({id:`sheet:${encodeURIComponent(name)}:image:${document.topics.length}`,path:[document.name,name,`第 ${row} 行图片`],locator:{sheet:name,row},text:`第 ${row} 行内嵌图片`,image:media.target});
   }
  }
 }
 if(!document.topics.length)throw Error('工作簿没有可读取的内容');
}
