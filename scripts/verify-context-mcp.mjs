import {mkdtemp,writeFile} from 'node:fs/promises';import os from 'node:os';import path from 'node:path';
import {Client} from '@modelcontextprotocol/sdk/client/index.js';import {StdioClientTransport} from '@modelcontextprotocol/sdk/client/stdio.js';import {Store} from '../dist/store.js';import {ProjectSchema} from '../dist/contracts.js';
const root=await mkdtemp(path.join(os.tmpdir(),'mtest-context-mcp-'));const store=new Store(root);await store.init();await store.put('projects','kntr',ProjectSchema.parse({id:'kntr',name:'只读 MCP 验收',appId:'tv.danmaku.bili',repositoryPath:'/Users/aeatho/Android/AndroidStudioProjects/kntr',contextProvider:'kntr-oops'}));
const client=new Client({name:'mtest-context-acceptance',version:'1'});const transport=new StdioClientTransport({command:process.execPath,args:[path.resolve('dist/cli.js'),'--home',root,'mcp'],stderr:'pipe'});
try{
 await client.connect(transport);const listed=await client.listTools();for(const name of ['mtest_context_contract','mtest_context_route','mtest_context_knowledge'])if(!listed.tools.some(t=>t.name===name))throw Error('Missing MCP tool '+name);
 const call=async(name,args)=>{const out=await client.callTool({name,arguments:args});if(out.isError)throw Error(JSON.stringify(out.content));return JSON.parse(out.content[0].text)};
 const owner=await call('mtest_context_contract',{projectId:'kntr'});if(owner.owner!=='ad-cyborg-query')throw Error('Wrong owner');
 const route=await call('mtest_context_route',{projectId:'kntr',operation:'route',query:'视频样式NA'});if(route.result.route.route_id!=='AD-SCENE-PAUSED-PAGE')throw Error('Wrong route');
 const missing=await client.callTool({name:'mtest_context_route',arguments:{projectId:'kntr',operation:'route',query:'MTEST_UNRESOLVED_ROUTE_9921'}});if(!missing.isError)throw Error('Unknown route did not remain explicit');
 const result={mcp:true,owner:owner.owner,ownerContractSha256:owner.sha256,provider:route.provider,routeId:route.result.route.route_id,unknownRouteRejected:true,knowledgeNetworkRead:'not exercised in this transport test',deviceActions:0};await writeFile('artifacts/context-mcp-acceptance.json',JSON.stringify(result,null,2));console.log(JSON.stringify(result));
}finally{await client.close();}
