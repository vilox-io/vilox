# Vela MCP tool inventory

Original catalog: 86. Default: 56 = 86 - 3 context proxies - 20 file-entry duplicates - 9 optional Bilibili tools + 1 generic project setup + 1 OOPS repair handoff. Bilibili profile: 65. Counts verified by MCP catalog tests.

| Original tool | Backend | Disposition |
| --- | --- | --- |
| vela_recover_device | session.recover | Retained; generic source/evidence/execution responsibility |
| vela_files | session.files | Retained; generic source/evidence/execution responsibility |
| vela_files_mutate | session.files.mutate | vela_file_control / request.operation=session.files.mutate |
| vela_files_pending | session.files.pending | vela_file_control / request.operation=session.files.pending |
| vela_files_outcome | session.files.outcome | vela_file_control / request.operation=session.files.outcome |
| vela_files_ack | session.files.ack | vela_file_control / request.operation=session.files.ack |
| vela_logs | session.logs | Retained; generic source/evidence/execution responsibility |
| vela_logs_cancel | session.logs.cancel | Retained; generic source/evidence/execution responsibility |
| vela_files_source_begin | session.files.source.begin | vela_file_source / request.operation=session.files.source.begin |
| vela_files_source_write | session.files.source.write | vela_file_source / request.operation=session.files.source.write |
| vela_files_source_seal | session.files.source.seal | vela_file_source / request.operation=session.files.source.seal |
| vela_files_source_status | session.files.source.status | vela_file_source / request.operation=session.files.source.status |
| vela_files_source_remove | session.files.source.remove | vela_file_source / request.operation=session.files.source.remove |
| vela_files_push | session.files.push | vela_file_upload / request.operation=session.files.push |
| vela_files_push_pending | session.files.push.pending | vela_file_upload / request.operation=session.files.push.pending |
| vela_files_push_outcome | session.files.push.outcome | vela_file_upload / request.operation=session.files.push.outcome |
| vela_files_push_cancel | session.files.push.cancel | vela_file_upload / request.operation=session.files.push.cancel |
| vela_files_push_ack | session.files.push.ack | vela_file_upload / request.operation=session.files.push.ack |
| vela_files_push_cleanup | session.files.push.cleanup | vela_file_upload / request.operation=session.files.push.cleanup |
| vela_files_pull | session.files.pull | vela_file_download / request.operation=session.files.pull |
| vela_files_pull_pending | session.files.pull.pending | vela_file_download / request.operation=session.files.pull.pending |
| vela_files_pull_outcome | session.files.pull.outcome | vela_file_download / request.operation=session.files.pull.outcome |
| vela_files_pull_chunk | session.files.pull.chunk | vela_file_download / request.operation=session.files.pull.chunk |
| vela_files_pull_cancel | session.files.pull.cancel | vela_file_download / request.operation=session.files.pull.cancel |
| vela_files_pull_ack | session.files.pull.ack | vela_file_download / request.operation=session.files.pull.ack |
| vela_files_pull_remove | session.files.pull.remove | vela_file_download / request.operation=session.files.pull.remove |
| vela_files_prepare | session.files.prepare | vela_file_control / request.operation=session.files.prepare |
| vela_files_release | session.files.release | vela_file_control / request.operation=session.files.release |
| vela_webview | session.webview | Retained; generic source/evidence/execution responsibility |
| vela_protocol | protocol.describe | Retained; generic source/evidence/execution responsibility |
| vela_contracts | contracts | Retained; generic source/evidence/execution responsibility |
| vela_context_contract | context.contract | Removed; calling OOPS workflow reads knowledge/source navigation directly |
| vela_context_route | context.route | Removed; calling OOPS workflow reads knowledge/source navigation directly |
| vela_context_knowledge | context.knowledge | Removed; calling OOPS workflow reads knowledge/source navigation directly |
| vela_repository | research.snapshot | Retained; generic source/evidence/execution responsibility |
| vela_search_code | research.search | Retained; generic source/evidence/execution responsibility |
| vela_read_code | research.read | Retained; generic source/evidence/execution responsibility |
| vela_save_analysis | research.save | Retained; generic source/evidence/execution responsibility |
| vela_baseline_from_flow | baseline.from_flow | Retained; generic source/evidence/execution responsibility |
| vela_read_baseline | baseline.read | Retained; generic source/evidence/execution responsibility |
| vela_list_ad_fixtures | fixture.list | Optional Bilibili catalog; guarded implementation retained, deeper backend extraction pending |
| vela_read_ad_fixture | fixture.read | Optional Bilibili catalog; guarded implementation retained, deeper backend extraction pending |
| vela_state | state | Retained; generic source/evidence/execution responsibility |
| vela_devices | devices | Retained; generic source/evidence/execution responsibility |
| vela_import_app_build | app.build.import | Retained; generic source/evidence/execution responsibility |
| vela_complete_task | host.complete | Retained; generic source/evidence/execution responsibility |
| vela_tasks | host.tasks | Retained; generic source/evidence/execution responsibility |
| vela_task | host.task | Retained; generic source/evidence/execution responsibility |
| vela_import_source | source.import | Retained; generic source/evidence/execution responsibility |
| vela_read_source | source.read | Retained; generic source/evidence/execution responsibility |
| vela_save_suite | suite.import | Retained; generic source/evidence/execution responsibility |
| vela_session_start | session.start | Retained; generic source/evidence/execution responsibility |
| vela_start_case | session.case | Retained; generic source/evidence/execution responsibility |
| vela_observe | session.observe | Retained; generic source/evidence/execution responsibility |
| vela_batch | session.batch | Retained; generic source/evidence/execution responsibility |
| vela_act | session.act | Retained; generic source/evidence/execution responsibility |
| vela_cancel | session.cancel | Retained; generic source/evidence/execution responsibility |
| vela_finish | session.finish | Retained; generic source/evidence/execution responsibility |
| vela_check | session.check | Retained; generic source/evidence/execution responsibility |
| vela_traffic | run.traffic.page | Retained; generic source/evidence/execution responsibility |
| vela_ad_exposure | run.ad-exposure | Optional Bilibili catalog; guarded implementation retained, deeper backend extraction pending |
| vela_feed_ad_exposure | run.feed-ad-exposure | Optional Bilibili catalog; guarded implementation retained, deeper backend extraction pending |
| vela_flow | run.flow | Retained; generic source/evidence/execution responsibility |
| vela_report | run.summary | Retained; generic source/evidence/execution responsibility |
| vela_input_fields | input.fields | Retained; generic source/evidence/execution responsibility |
| vela_input_variants | input.variants | Retained; generic source/evidence/execution responsibility |
| vela_read_sample | sample.read | Retained; generic source/evidence/execution responsibility |
| vela_scenario_from_sample | scenario.sample | Retained; generic source/evidence/execution responsibility |
| vela_read_seed | seed.read | Retained; generic source/evidence/execution responsibility |
| vela_scenario_from_seed | scenario.seed | Retained; generic source/evidence/execution responsibility |
| vela_create_scenario | scenario.create | Retained; generic source/evidence/execution responsibility |
| vela_underplayer_fixture | scenario.underplayer | Optional Bilibili catalog; guarded implementation retained, deeper backend extraction pending |
| vela_feed_ad_fixture | scenario.feed_ad | Optional Bilibili catalog; guarded implementation retained, deeper backend extraction pending |
| vela_splash_fixture | scenario.splash | Optional Bilibili catalog; guarded implementation retained, deeper backend extraction pending |
| vela_placement_fixture | scenario.placement | Optional Bilibili catalog; guarded implementation retained, deeper backend extraction pending |
| vela_story_ad_fixture | scenario.story_ad | Optional Bilibili catalog; guarded implementation retained, deeper backend extraction pending |
| vela_claim_task | host.claim | Retained; generic source/evidence/execution responsibility |
| vela_start_work | work.create | Retained; generic source/evidence/execution responsibility |
| vela_work | work.get | Retained; generic source/evidence/execution responsibility |
| vela_works | work.list | Retained; generic source/evidence/execution responsibility |
| vela_pause_work | work.pause | Retained; generic source/evidence/execution responsibility |
| vela_continue_work | work.continue | Retained; generic source/evidence/execution responsibility |
| vela_verify_work | work.verify | Retained; generic source/evidence/execution responsibility |
| vela_regress_work | work.regress | Retained; generic source/evidence/execution responsibility |
| vela_image | run.image | Retained; generic source/evidence/execution responsibility |
| vela_source_image | source.image | Retained; generic source/evidence/execution responsibility |

New entries: `vela_configure_project` configures a generic project; `vela_repair` exposes prepare/get/record/verify for the current-host OOPS repair workflow. File grouping preserves each original backend method, schema and task/claim authorization. Bilibili profile changes discovery only.

The nine business tool definitions and host guidance are isolated under `src/extensions/bilibili`; their underlying workbench implementations are not yet fully extracted into a separately deployable module.
