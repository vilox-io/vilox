import test from 'node:test';import assert from 'node:assert/strict';
import {zipSync,strToU8} from 'fflate';import {parseSource} from '../intake.js';
const zip=(files:Record<string,string>)=>zipSync(Object.fromEntries(Object.entries(files).map(([name,value])=>[name,strToU8(value)])));
test('CSV preserves multiline fields, exact IDs, original statuses and row identity',()=>{
 const doc=parseSource('cases.csv',strToU8('\uFEFF描述,ID,状态\r\n"点按钮,再返回\n核对",9223372036854775807,已修复\r\n"双""引号",2,待确认'));
 assert.equal(doc.topics.length,3);assert.equal(doc.topics[1]!.cells![0]!.value,'点按钮,再返回\n核对');assert.equal(doc.topics[1]!.cells![1]!.value,'9223372036854775807');assert.equal(doc.topics[1]!.cells![2]!.value,'已修复');assert.equal(doc.topics[2]!.cells![0]!.ref,'A3');
 assert.throws(()=>parseSource('bad.csv',strToU8('"abc" x,def')),/无效/);assert.throws(()=>parseSource('bad.csv',strToU8('"abc')),/未闭合/);
});

test('XLSX preserves sheets, rich text, numeric lexical value, hyperlinks, formula cache and anchored image',()=>{
 const bytes=zip({
  'xl/workbook.xml':'<workbook><sheets><sheet name="Android" r:id="s1"/><sheet name="iOS" r:id="s2"/></sheets></workbook>',
  'xl/_rels/workbook.xml.rels':'<Relationships><Relationship Id="s1" Target="worksheets/sheet1.xml"/><Relationship Id="s2" Target="worksheets/sheet2.xml"/></Relationships>',
  'xl/sharedStrings.xml':'<sst><si><r><t>待</t></r><r><t>验收</t></r></si></sst>',
  'xl/worksheets/sheet1.xml':'<worksheet><sheetData><row r="4"><c r="A4" t="s"><v>0</v></c><c r="B4"><v>9223372036854775807</v></c><c r="C4" t="s"/><c r="D4"><f>1+1</f><v>2</v></c></row></sheetData><hyperlinks><hyperlink ref="A4" r:id="link"/></hyperlinks><drawing r:id="drawing"/></worksheet>',
  'xl/worksheets/_rels/sheet1.xml.rels':'<Relationships><Relationship Id="link" Target="https://example.test/mock?a=1&amp;b=2" TargetMode="External"/><Relationship Id="drawing" Target="../drawings/drawing1.xml"/></Relationships>',
  'xl/worksheets/sheet2.xml':'<worksheet><sheetData><row r="2"><c r="A2" t="inlineStr"><is><t>iOS 字段</t></is></c></row></sheetData></worksheet>',
  'xl/drawings/drawing1.xml':'<xdr:wsDr><xdr:oneCellAnchor><xdr:from><xdr:row>3</xdr:row></xdr:from><xdr:pic><xdr:blipFill><a:blip r:embed="image"/></xdr:blipFill></xdr:pic></xdr:oneCellAnchor></xdr:wsDr>',
  'xl/drawings/_rels/drawing1.xml.rels':'<Relationships><Relationship Id="image" Target="../media/image1.png"/></Relationships>',
  'xl/media/image1.png':'fixture-image',
 });
 const doc=parseSource('cases.xlsx',bytes);assert.equal(doc.topics.length,3);assert.deepEqual(doc.topics[0]!.locator,{sheet:'Android',row:4});assert.equal(doc.topics[0]!.cells![0]!.value,'待验收');assert.equal(doc.topics[0]!.cells![1]!.value,'9223372036854775807');assert.equal(doc.topics[0]!.cells![2]!.formula,'1+1');assert.equal(doc.topics[0]!.links![0]!.target,'https://example.test/mock?a=1&b=2');assert.equal(doc.topics[1]!.image,'xl/media/image1.png');assert.equal(doc.topics[2]!.locator!.sheet,'iOS');
});

test('unsupported binaries and malformed text are rejected instead of becoming test requirements',()=>{
 assert.throws(()=>parseSource('old.xls',new Uint8Array([0xd0,0xcf])),/不支持/);
 assert.throws(()=>parseSource('disguised.txt',new Uint8Array([80,75,3,4])),/二进制/);
 assert.throws(()=>parseSource('invalid.txt',new Uint8Array([0xff])),/UTF-8/);
});
