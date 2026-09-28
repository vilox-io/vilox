const labels:Record<string,string>={mtest_read_source:'阅读原始要求',mtest_source_image:'核对参考图',mtest_context_contract:'读取知识查询约定',mtest_context_knowledge:'查阅业务知识',mtest_context_route:'定位对应模块',mtest_repository:'核对源码版本',mtest_search_code:'定位字段与依赖',mtest_read_code:'阅读实际字段消费',mtest_protocol:'核对 PB 字段与存在性',mtest_save_analysis:'保存需求分析',mtest_save_suite:'保存检查清单',mtest_read_sample:'读取所提供的数据',mtest_scenario_from_sample:'从样本生成独立数据',mtest_create_scenario:'准备独立 Mock',mtest_baseline_from_flow:'固定接口输入',mtest_start_case:'开始当前用例',mtest_observe:'观察当前界面',mtest_batch:'执行已确定的步骤',mtest_check:'核对实际结果',mtest_finish:'保存本次证据',mtest_complete_task:'汇总本阶段结果'};
export function workActivity(event:any){
 const item=event?.item;if(item?.type!=='mcp_tool_call')return;
 return{at:new Date().toISOString(),label:labels[item.tool]??'处理当前验证步骤',completed:event.type==='item.completed'};
}
