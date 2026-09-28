const labels:Record<string,string>={vela_read_source:'阅读原始要求',vela_source_image:'核对参考图',vela_context_contract:'读取知识查询约定',vela_context_knowledge:'查阅业务知识',vela_context_route:'定位对应模块',vela_repository:'核对源码版本',vela_search_code:'定位字段与依赖',vela_read_code:'阅读实际字段消费',vela_protocol:'核对 PB 字段与存在性',vela_save_analysis:'保存需求分析',vela_save_suite:'保存检查清单',vela_read_sample:'读取所提供的数据',vela_scenario_from_sample:'从样本生成独立数据',vela_create_scenario:'准备独立 Mock',vela_baseline_from_flow:'固定接口输入',vela_start_case:'开始当前用例',vela_observe:'观察当前界面',vela_batch:'执行已确定的步骤',vela_check:'核对实际结果',vela_finish:'保存本次证据',vela_complete_task:'汇总本阶段结果'};
export function workActivity(event:any){
 const item=event?.item;if(item?.type!=='mcp_tool_call')return;
 return{at:new Date().toISOString(),label:labels[item.tool]??'处理当前验证步骤',completed:event.type==='item.completed'};
}
