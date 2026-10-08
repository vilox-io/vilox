import parseSpdx from 'spdx-expression-parse';

export const approvedLicenses=new Set(['MIT','ISC','0BSD','BSD-2-Clause','BSD-3-Clause','Apache-2.0','BlueOak-1.0.0','CC0-1.0','Unlicense','WTFPL','MPL-2.0','Python-2.0','Zlib','CC-BY-3.0','CC-BY-4.0','AFL-2.1']);
const forbidden=/^(?:AGPL|SSPL|BUSL|BSL-1\.1|FSL-1|UNLICENSED|Commons-Clause)(?:-|$)/i;
const parse=expression=>parseSpdx(expression.replace(/(^|[\s()])(and|or|with)(?=$|[\s()])/gi,(_match,prefix,operator)=>prefix+operator.toUpperCase()));
const term=node=>node.license+(node.plus?'+':'')+(node.exception?' WITH '+node.exception:'');

/** An OR offers a license choice; AND requires every term. WITH is part of the
 * approved term, never discarded. Invalid SPDX or unclassified terms fail closed. */
export function licenseAllowed(expression,allow=approvedLicenses){
 if(typeof expression!=='string'||!expression.trim())return false;
 const evaluate=node=>node.conjunction==='or'?evaluate(node.left)||evaluate(node.right):node.conjunction==='and'?evaluate(node.left)&&evaluate(node.right):!forbidden.test(node.license)&&allow.has(term(node));
 try{return evaluate(parse(expression));}catch{return false;}
}

export function licenseExceptions(document){
 if(document.formatVersion!==1||!Array.isArray(document.exceptions))throw Error('Invalid license exception manifest');
 const entries=new Map();
 for(const group of document.exceptions){
  if(!Array.isArray(group.packages)||!group.packages.length||!Array.isArray(group.allow)||!group.allow.length||typeof group.reason!=='string'||!group.reason.trim())throw Error('License exceptions require exact packages, approved terms and a reason');
  for(const expression of group.allow){const node=parse(expression);if(node.conjunction||forbidden.test(node.license))throw Error('Forbidden or composite license exception: '+expression);}
  const allow=new Set([...approvedLicenses,...group.allow]);
  for(const pkg of group.packages){
   if(typeof pkg.name!=='string'||!pkg.name||typeof pkg.version!=='string'||!/^\d+\.\d+\.\d+(?:-[A-Za-z0-9.-]+)?$/.test(pkg.version))throw Error('License exception must pin a package version');
   const key=pkg.name+'@'+pkg.version;if(entries.has(key))throw Error('Duplicate license exception: '+key);
   entries.set(key,allow);
  }
 }
 return entries;
}
