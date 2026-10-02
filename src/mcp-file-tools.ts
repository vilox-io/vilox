import {z} from 'zod';

export type McpToolDefinition=[name:string,description:string,method:string,input:Record<string,z.ZodType>];
const groups=[
 {name:'vela_file_control',method:'files.control',description:'Prepare/release owned simulator file tools, explicitly mutate App paths, or inspect/acknowledge retained mutation outcomes. Unknown outcomes never authorize replay. ACK requires verified original resource revocation.',members:['session.files.prepare','session.files.release','session.files.mutate','session.files.pending','session.files.outcome','session.files.ack']},
 {name:'vela_file_source',method:'files.source',description:'Stage one private host upload source: begin, write bounded chunks, seal, inspect status or remove. Source IDs remain scoped to the owned App/device. This does not upload to the device.',members:['session.files.source.begin','session.files.source.write','session.files.source.seal','session.files.source.status','session.files.source.remove']},
 {name:'vela_file_upload',method:'files.upload',description:'Upload a sealed source or inspect/cancel/acknowledge/clean up its original transfer. A lost reply requires original-ID outcome inspection, never replay. Cleanup preserves the destination and original result.',members:['session.files.push','session.files.push.pending','session.files.push.outcome','session.files.push.cancel','session.files.push.ack','session.files.push.cleanup']},
 {name:'vela_file_download',method:'files.download',description:'Pull a complete App file, inspect pending/original outcomes, read bounded retained chunks, cancel, acknowledge unknown or remove the private host artifact. No arbitrary host path. Preserve original transfer IDs and uncertainty; never replay.',members:['session.files.pull','session.files.pull.pending','session.files.pull.outcome','session.files.pull.chunk','session.files.pull.cancel','session.files.pull.ack','session.files.pull.remove']},
] as const;

/** Group only presentation. Each operation retains its original schema and server authorization. */
export function consolidateFileTools(tools:McpToolDefinition[],allowed?:ReadonlySet<string>):McpToolDefinition[]{
 const selected=tools.filter(([, ,method])=>!allowed||allowed.has(method));
 const members=new Set<string>(groups.flatMap(group=>[...group.members]));
 const result=selected.filter(([, ,method])=>!members.has(method));
 for(const group of groups){
  const choices=selected.filter(([, ,method])=>(group.members as readonly string[]).includes(method));
  if(!choices.length)continue;
  const requests=choices.map(([,description,method,input])=>z.object({operation:z.literal(method),...input}).strict().describe(description));
  result.push([group.name,group.description,group.method,{request:z.discriminatedUnion('operation',requests as [typeof requests[number],...typeof requests])}]);
 }
 return result;
}

export function resolveFileTool(method:string,input:Record<string,unknown>){
 const group=groups.find(group=>group.method===method);
 if(!group)return{method,input};
 const {request,...scope}=input;
 if(!request||typeof request!=='object'||Array.isArray(request))throw Error('A file operation request is required');
 const {operation,...params}=request as Record<string,unknown>;
 if(typeof operation!=='string'||!(group.members as readonly string[]).includes(operation))throw Error('Unknown file operation');
 return{method:operation,input:{...params,...scope}};
}
