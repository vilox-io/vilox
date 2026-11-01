import { transform } from "esbuild";
import { parse } from "acorn";
import { hash } from "./runtime.js";
import type { SyntaxNode } from "./asset-closure.js";

export interface StaticAuthorTest { title: string; options: Record<string, unknown>; setup: boolean; cleanup: boolean; checks: number; modelDependent: boolean; dependencyProof: "sdk-only" | "unproven" }
export interface StaticAuthorAnalysis { sourceHash: string; dependencyProof: "sdk-only" | "unproven"; tests: StaticAuthorTest[] }
const unavailable = Symbol("dynamic expression");
function value(node: SyntaxNode | undefined, constants: Map<string,unknown>): unknown | typeof unavailable {
  if (!node) return unavailable;
  if (node.type === "Literal" && !node.regex && typeof node.value !== "bigint") return node.value;
  if (node.type === "Identifier") return constants.has(node.name) ? constants.get(node.name) : unavailable;
  if (node.type === "UnaryExpression" && node.operator === "-" && node.argument.type === "Literal" && typeof node.argument.value === "number") return -node.argument.value;
  if (node.type === "ArrayExpression") { const elements=node.elements.map((item:SyntaxNode)=>value(item,constants));return elements.includes(unavailable)?unavailable:elements; }
  if (node.type === "ObjectExpression") { const object:Record<string,unknown>={};for(const property of node.properties){if(property.type!=="Property"||(property.computed&&!(property.key.type==="Literal"&&typeof property.key.value==="string"))||property.kind!=="init"||property.method)return unavailable;const key=property.computed?property.key.value:property.key.name??property.key.value;const item=value(property.value,constants);if(typeof key!=="string"||item===unavailable)return unavailable;Object.defineProperty(object,key,{value:item,enumerable:true,writable:true,configurable:true});}return object; }
  return unavailable;
}
function property(node: SyntaxNode): string | undefined { return node.type==="MemberExpression"&&!node.computed&&node.property.type==="Identifier"?node.property.name:undefined; }
const operations = new Set(["wait","check.ui","check.network","check.backend","check.value","check.visual"]);
const methods:Record<string,Record<string,string>>={
  context:{}, app:{locator:"locator",getByRole:"locator",getByLabel:"locator",getByText:"locator",getByTestId:"locator",getByPlaceholder:"locator",launch:"value",terminate:"value",background:"value"},
  ui:{locator:"locator",getByRole:"locator",getByLabel:"locator",getByText:"locator",getByTestId:"locator",getByPlaceholder:"locator",tap:"value",type:"value",swipe:"value",key:"value",drag:"value",pinch:"value",observe:"value",read:"value",wait:"value",keyboardVisible:"value",resolve:"value"},
  locator:{locator:"locator",getByRole:"locator",getByLabel:"locator",getByText:"locator",getByTestId:"locator",getByPlaceholder:"locator",filter:"locator",and:"locator",or:"locator",nth:"locator",first:"locator",last:"locator",click:"value",tap:"value",longPress:"value",doubleTap:"value",type:"value",fill:"value",clear:"value",check:"value",uncheck:"value",dragTo:"value",pinch:"value",scroll:"value",scrollIntoViewIfNeeded:"value",collect:"value",textContent:"value",inputValue:"value",isEnabled:"value",isChecked:"value",isFocused:"value",count:"value",boundingBox:"value",screenshot:"value",waitFor:"value"},
  ai:{tap:"value",type:"value"},
  sdk:{connect:"value",call:"value"},
  net:{observe:"value",record:"recording",replay:"mock",decode:"value",request:"request",capture:"value",mock:"mock",uniqueId:"value",expectHit:"check",proxy:"value",flows:"value",fields:"value"}, request:{wait:"value"}, mock:{stop:"value"},recording:{stop:"value"},
  backend:{get:"value",post:"value",delete:"value"}, testInfo:{attach:"value"},
  web:{page:"page",targets:"value"}, page:{frame:"page",shadow:"page",locator:"locator",getByRole:"locator",getByText:"locator",getByLabel:"locator",getByTestId:"locator",mutate:"value",assertion:"check"},
  assertion:{toEqual:"check",toBeVisible:"check",toHaveText:"check",toBeChecked:"check",toHaveBeenCalled:"check",toHaveBeenCalledWith:"check"},
};

// Eligibility is intentionally narrower than TypeScript execution. Unknown
// imports, callbacks, dynamic dispatch or ambient Node calls remain unproven;
// Engine independently forbids inference during every qualification attempt.
export async function analyzeTypeScript(source: string): Promise<StaticAuthorAnalysis> {
  const javascript=await transform(source,{loader:"ts",target:"esnext"});
  return analyzeJavaScript(javascript.code,source);
}
export function analyzeJavaScript(javascript: string, source: string): StaticAuthorAnalysis {
  const tree=parse(javascript,{ecmaVersion:"latest",sourceType:"module"}) as unknown as SyntaxNode;
  const constants=new Map<string,unknown>(), imports=new Map<string,string>();
  const tests:Array<{title:string;options:Record<string,unknown>;callback:SyntaxNode}>=[], before:SyntaxNode[]=[],after:SyntaxNode[]=[];
  let proven=true;
  for(const node of tree.body){
    if(node.type==="ImportDeclaration"){
      if(node.source.value!=="@vilox/test"){proven=false;continue;}
      for(const specifier of node.specifiers){const name=specifier.imported?.name;if(specifier.type!=="ImportSpecifier"||!["test","expect","op","beforeEach","afterEach","defineConfig"].includes(name)){proven=false;continue;}imports.set(specifier.local.name,name);}
      continue;
    }
    if(node.type==="VariableDeclaration"&&node.kind==="const"){
      for(const declaration of node.declarations){const item=value(declaration.init,constants);if(declaration.id.type!=="Identifier"||item===unavailable){proven=false;continue;}constants.set(declaration.id.name,item);}continue;
    }
    if(node.type==="ExportDefaultDeclaration"){
      const declaration=node.declaration;const config=declaration.type==="CallExpression"&&imports.get(declaration.callee.name)==="defineConfig"?declaration.arguments[0]:declaration;
      if(value(config,constants)===unavailable)proven=false;continue;
    }
    if(node.type!=="ExpressionStatement"||node.expression.type!=="CallExpression"){proven=false;continue;}
    const call=node.expression, name=imports.get(call.callee.name);
    const hook=call.callee.type==="MemberExpression"&&imports.get(call.callee.object.name)==="test"?property(call.callee):name;
    if(hook==="beforeEach"||hook==="afterEach"){(hook==="beforeEach"?before:after).push(call.arguments[0]);continue;}
    if(name!=="test"){proven=false;continue;}
    const title=value(call.arguments[0],constants),options=value(call.arguments[1],constants);
    if(typeof title!=="string"||!options||typeof options!=="object"||Array.isArray(options)||call.arguments.length!==3){proven=false;continue;}
    tests.push({title,options:options as Record<string,unknown>,callback:call.arguments[2]});
  }
  const analyzeCallback=(callback:SyntaxNode)=>{
    let modelDependent=false,checks=0,calls=0;
    if(!callback||!["ArrowFunctionExpression","FunctionExpression"].includes(callback.type)||callback.params.length!==1||callback.params[0].type!=="Identifier"||callback.body.type!=="BlockStatement")return {proven:false,modelDependent,checks,calls};
    const bindings=new Map<string,string>([[callback.params[0].name,"context"]]);
    const expression=(node:SyntaxNode|undefined):string|undefined=>{
      if(!node)return;
      if(value(node,constants)!==unavailable)return "value";
      if(node.type==="Identifier")return bindings.get(node.name);
      if(node.type==="AwaitExpression")return expression(node.argument);
      if(node.type==="ObjectExpression")return node.properties.every((p:SyntaxNode)=>p.type==="Property"&&(!p.computed||(p.key.type==="Literal"&&typeof p.key.value==="string"))&&p.kind==="init"&&!p.method&&expression(p.value))?"value":undefined;
      if(node.type==="ArrayExpression")return node.elements.every((element:SyntaxNode)=>expression(element))?"value":undefined;
      if(node.type==="MemberExpression"){
        const owner=expression(node.object),name=property(node);
        if(owner==="context"&&name&&["app","ui","net","backend","testInfo","web"].includes(name))return name;
        if(owner==="context"&&name==="agent"){modelDependent=true;return;}
        if(owner==="app"&&name==="ai")return "ai";
        if(owner==="app"&&name==="sdk")return "sdk";
        if(owner==="assertion"&&name==="not")return "assertion";
        return;
      }
      if(node.type!=="CallExpression"||node.optional)return;
      const name=node.callee.type==="Identifier"?imports.get(node.callee.name):undefined;
      if(name==="expect")return node.arguments.every((argument:SyntaxNode)=>expression(argument))?"assertion":undefined;
      if(name==="op"){
        const operation=value(node.arguments[0],constants);
        if(typeof operation==="string"&&operation.startsWith("agent."))modelDependent=true;
        if(typeof operation!=="string"||!operations.has(operation)||node.arguments.length!==2||value(node.arguments[1],constants)===unavailable)return;
        if(operation.startsWith("check."))checks++;calls++;
        return "value";
      }
      const owner=node.callee.type==="MemberExpression"?expression(node.callee.object):undefined,method=property(node.callee);
      if(!owner||!method||!methods[owner]?.[method]||!node.arguments.every((argument:SyntaxNode)=>expression(argument)))return;
      const result=methods[owner][method];if(result==="check")checks++;if(result!=="locator"&&result!=="assertion"&&result!=="request")calls++;return result;
    };
    let valid=true;
    for(const statement of callback.body.body){
      if(statement.type==="ExpressionStatement"){if(!expression(statement.expression))valid=false;}
      else if(statement.type==="ReturnStatement"){if(!expression(statement.argument))valid=false;}
      else if(statement.type==="VariableDeclaration"&&statement.kind==="const"){
        for(const declaration of statement.declarations){const capability=expression(declaration.init);if(declaration.id.type!=="Identifier"||!capability){valid=false;continue;}bindings.set(declaration.id.name,capability);}
      }else valid=false;
    }
    return {proven:valid,modelDependent,checks,calls};
  };
  const setup=before.map(analyzeCallback),cleanup=after.map(analyzeCallback);
  const hooksProven=[...setup,...cleanup].every(result=>result.proven);
  return {sourceHash:hash(source),dependencyProof:proven?"sdk-only":"unproven",tests:tests.map(test=>{
    const body=analyzeCallback(test.callback),all=[...setup,body,...cleanup];
    return {title:test.title,options:test.options,setup:setup.some(result=>result.calls>0),cleanup:cleanup.some(result=>result.calls>0),checks:all.reduce((sum,result)=>sum+result.checks,0),modelDependent:all.some(result=>result.modelDependent),dependencyProof:proven&&hooksProven&&body.proven?"sdk-only":"unproven"};
  })};
}
