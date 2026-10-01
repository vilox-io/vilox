import {McpServer} from '@modelcontextprotocol/sdk/server/mcp.js';
import {StdioServerTransport} from '@modelcontextprotocol/sdk/server/stdio.js';
import {z} from 'zod';
import {connectDeviceRuntime,type DeviceClient} from './client.js';
import {deviceOperations,operationInputs,isOperation,validateDeviceCall} from './operations.js';
import {id} from './identity.js';

/** Tools are generated from the same contracts used by CLI, SDK and daemon. */
export async function serveDeviceMcp(root:string){
  const server=new McpServer({name:'vela-device',version:'0.3.0'});let client:DeviceClient|undefined;
  for(const [method,definition] of Object.entries(deviceOperations)){
    const schema=isOperation(method)?z.object({sessionId:z.string(),requestId:z.string().optional(),...operationInputs[method].shape}).strict():definition.schema;
    const externalAction=['open','act','batch','webview','files_mutate','files_push','files_push_cleanup'].includes(method);
    server.registerTool('device_'+method,{description:definition.description,inputSchema:schema,annotations:{readOnlyHint:definition.readOnly,destructiveHint:externalAction||method==='files_pull_remove'||method==='files_source_remove',openWorldHint:externalAction}},async(input:any)=>{
      try{
        const {sessionId,requestId,...args}=input;
        const params=validateDeviceCall(method,isOperation(method)?{sessionId,requestId:requestId??id('request'),input:args}:input);
        if(!client?.connected){client?.close();client=await connectDeviceRuntime(root);}
        const result=await client.call(method,params);
        if(method==='image')return{content:[{type:'text' as const,text:JSON.stringify({snapshotId:result.snapshotId,coordinates:result.coordinates,instruction:'tap_point uses normalized coordinates: divide image x/y by original imageWidth/imageHeight; do not pass image pixels as screen points.'})},{type:'image' as const,mimeType:result.mimeType,data:result.data}]};
        return{...(result?.status&&result.status!=='completed'?{isError:true}:{}),content:[{type:'text' as const,text:JSON.stringify(result)}]};
      }catch(error){const failure=error as {code?:string;dispatched?:boolean;rpcCode?:number};return{isError:true,content:[{type:'text' as const,text:JSON.stringify({code:failure.code??'DEVICE_ERROR',message:String(error),...(typeof failure.dispatched==='boolean'?{dispatched:failure.dispatched}:{}),...(typeof failure.rpcCode==='number'?{rpcCode:failure.rpcCode}:{}),...(input.requestId?{requestId:input.requestId}:{})})}]};}
    });
  }
  await server.connect(new StdioServerTransport());
  const close=()=>{client?.close();void server.close();};process.once('SIGTERM',close);process.once('SIGINT',close);return{server,close};
}
