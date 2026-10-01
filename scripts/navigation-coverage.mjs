// Independent acceptance for this navigation request, not an NLP coverage oracle.
export function navigationCoverage(suite){
 const checks=suite.cases.flatMap(c=>c.checks);
 const input=state=>checks.some(c=>c.kind==='ui_element'&&c.elementSelector?.role==='textbox'&&c.elementState===state&&c.expected===true&&c.operator==='equals'&&c.phase==='after_step');
 const home=checks.some(c=>(c.kind==='ui_element'&&c.elementSelector?.text==='For You'&&c.elementState==='visible'&&c.expected===true&&c.operator==='equals')||(c.kind==='ui_text'&&c.expected==='For You'&&['equals','contains'].includes(c.operator)));
 return {searchInputVisible:input('visible'),searchInputEditable:input('editable'),returnedHome:home};
}
