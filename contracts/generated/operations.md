# Generated Vilox operation catalog

Source: `contracts/schema.json`. MCP names identify canonical tools; the declared project policy and delegated scope determine exposure. Empty entries are internal, require interactive approval, or are served by a local lifecycle command.

| Engine method | CLI | MCP | MCP policy | Workspace | Scope |
|---|---|---|---|---|---|
| `attempt.op` | `vilox attempt op` | — | — | required | `attempt` |
| `auth.delegateDevice` | — | — | — | optional | `bootstrap.mcp` |
| `auth.delegateMcp` | — | — | — | required | `bootstrap.mcp` |
| `auth.delegateProgram` | — | — | — | required | `view` |
| `auth.revokeProgram` | — | — | — | required | `view` |
| `baseline.accept` | `vilox baseline accept` | — | — | required | `policy.admin` |
| `case.collect` | `vilox case collect` | `vilox_case_collect` | run | required | `run` |
| `case.exportTS` | `vilox case export-ts` | `vilox_case_export_ts` | view | required | `view` |
| `case.freeze` | `vilox case freeze` | `vilox_case_freeze` | freeze | required | `run` |
| `case.get` | `vilox case get` | `vilox_case_get` | view | required | `view` |
| `case.list` | `vilox case list` | `vilox_case_list` | view | required | `view` |
| `case.planDraft` | `vilox case plan-draft` | `vilox_case_plan_draft` | run | required | `run` |
| `case.qualify` | `vilox case qualify` | `vilox_case_qualify` | run | required | `run` |
| `case.save` | `vilox case save` | `vilox_case_save` | run | required | `run` |
| `case.tryDraft` | `vilox case try-draft` | `vilox_case_try_draft` | run | required | `run` |
| `device.alias` | `vilox device alias` | — | — | required | `policy.admin` |
| `device.app.install` | `vilox device app install` | `vilox_device_app_install` | device | optional | `device.manage` |
| `device.app.launch` | `vilox device app launch` | `vilox_device_app_launch` | device | optional | `device.manage` |
| `device.app.list` | `vilox device app list` | `vilox_device_app_list` | view | optional | `view` |
| `device.app.open-url` | `vilox device app open-url` | `vilox_device_app_open_url` | device | optional | `device.manage` |
| `device.app.reconcile` | `vilox device app reconcile` | `vilox_device_app_reconcile` | device | optional | `device.manage` |
| `device.app.recovery.execute` | `vilox device app recovery execute` | — | — | optional | `device.manage` |
| `device.app.recovery.plan` | `vilox device app recovery plan` | `vilox_device_app_recovery_plan` | view | optional | `view` |
| `device.app.releaseUnknown` | `vilox device app release-unknown` | — | — | optional | `device.manage` |
| `device.app.terminate` | `vilox device app terminate` | `vilox_device_app_terminate` | device | optional | `device.manage` |
| `device.app.uninstall` | `vilox device app uninstall` | `vilox_device_app_uninstall` | device | optional | `device.manage` |
| `device.candidates` | `vilox device candidates` | `vilox_device_candidates` | view | optional | `view` |
| `device.closePreparationResources` | `vilox device close-preparation-resources` | — | — | required | `policy.admin` |
| `device.connectWireless` | `vilox device connect-wireless` | — | — | required | `control.manual` |
| `device.diagnostics` | `vilox device diagnostics` | `vilox_device_diagnostics` | view | optional | `view` |
| `device.list` | `vilox device list` | `vilox_device_list` | view | optional | `view` |
| `device.operation.get` | `vilox device operation get` | `vilox_device_operation_get` | view | optional | `view` |
| `device.preparations` | `vilox device preparations` | `vilox_device_preparations` | view | required | `view` |
| `device.prepare` | `vilox device prepare` | `vilox_device_prepare` | device | required | `control.manual` |
| `device.readiness` | `vilox device readiness` | `vilox_device_readiness` | view | optional | `view` |
| `device.reattach` | `vilox device reattach` | `vilox_device_reattach` | device | required | `control.manual` |
| `device.resetExecution` | `vilox device reset-execution` | `vilox_device_reset_execution` | device | required | `control.manual` |
| `engine.shutdownStatus` | — | `vilox_engine_shutdown_status` | view | optional | `view` |
| `engine.status` | — | `vilox_engine_status` | view | optional | `view` |
| `engine.stop` | — | — | — | optional | `engine.manage` |
| `evidence.read` | `vilox evidence read` | `vilox_evidence_read` | view | required | `view` |
| `explore.start` | `vilox explore start` | `vilox_explore_start` | run | required | `run` |
| `goal.decide` | `vilox goal decide` | `vilox_goal_decide` | run | required | `run` |
| `goal.get` | `vilox goal get` | `vilox_goal_get` | view | required | `view` |
| `manual.action` | `vilox manual action` | `vilox_manual_action` | device | required | `control.manual` |
| `manual.close` | `vilox manual close` | `vilox_manual_close` | device | required | `control.manual` |
| `manual.collect` | `vilox manual collect` | `vilox_manual_collect` | device | required | `control.manual` |
| `manual.input` | `vilox manual input` | `vilox_manual_input` | device | required | `control.manual` |
| `manual.observe` | `vilox manual observe` | `vilox_manual_observe` | device | required | `control.manual` |
| `manual.open` | `vilox manual open` | `vilox_manual_open` | device | required | `control.manual` |
| `manual.renew` | `vilox manual renew` | `vilox_manual_renew` | device | required | `control.manual` |
| `manual.scroll` | `vilox manual scroll` | `vilox_manual_scroll` | device | required | `control.manual` |
| `manual.stop` | `vilox manual stop` | `vilox_manual_stop` | device | required | `control.manual` |
| `manual.wait` | `vilox manual wait` | `vilox_manual_wait` | device | required | `control.manual` |
| `media.close` | `vilox media close` | `vilox_media_close` | device | required | `control.manual` |
| `media.open` | `vilox media open` | `vilox_media_open` | device | required | `control.manual` |
| `model.configure` | `vilox model configure` | — | — | required | `policy.admin` |
| `model.get` | `vilox model get` | `vilox_model_get` | view | required | `view` |
| `model.review` | `vilox model review` | `vilox_model_review` | run | required | `run` |
| `network.apply` | `vilox network apply` | `vilox_network_apply` | network | required | `network.manual` |
| `network.ca` | `vilox network ca` | `vilox_network_ca` | network | required | `network.manual` |
| `network.close` | `vilox network close` | `vilox_network_close` | network | required | `network.manual` |
| `network.decodeProto` | `vilox network decode-proto` | — | — | required | `view` |
| `network.flowRead` | `vilox network flow-read` | `vilox_network_flow_read` | view | required | `view` |
| `network.flows` | `vilox network flows` | `vilox_network_flows` | view | required | `view` |
| `network.mockState.get` | `vilox network state get` | `vilox_network_state_get` | view | required | `view` |
| `network.mockState.reset` | `vilox network state reset` | `vilox_network_state_reset` | network | required | `network.manual` |
| `network.open` | `vilox network open` | `vilox_network_open` | network | required | `network.manual` |
| `network.prepareRoute` | `vilox network prepare-route` | `vilox_network_prepare_route` | network | required | `network.manual` |
| `network.resume` | `vilox network resume` | `vilox_network_resume` | network | required | `network.manual` |
| `network.review` | `vilox network review` | `vilox_network_review` | network | required | `network.manual` |
| `network.route` | `vilox network route` | `vilox_network_route` | view | required | `view` |
| `network.rules.save` | `vilox network rules save` | `vilox_network_rules_save` | network | required | `network.manual` |
| `network.snapshot` | `vilox network snapshot` | `vilox_network_snapshot` | network | required | `network.manual` |
| `network.snapshotFlows` | `vilox network snapshot-flows` | `vilox_network_snapshot_flows` | view | required | `view` |
| `network.snapshotInfo` | `vilox network snapshot-info` | `vilox_network_snapshot_info` | view | required | `view` |
| `network.snapshots` | `vilox network snapshots` | `vilox_network_snapshots` | view | required | `view` |
| `network.status` | `vilox network status` | `vilox_network_status` | view | required | `view` |
| `network.streamChunks` | `vilox network stream-chunks` | `vilox_network_stream_chunks` | view | required | `view` |
| `plugin.copyAsset` | `vilox plugin asset copy` | `vilox_plugin_asset_copy` | run | required | `run` |
| `plugin.createCase` | `vilox plugin case create` | `vilox_plugin_case_create` | run | required | `run` |
| `plugin.enable` | `vilox plugin enable` | — | — | optional | `policy.admin` |
| `plugin.install` | `vilox plugin install` | — | — | optional | `policy.admin` |
| `plugin.list` | `vilox plugin list` | `vilox_plugin_list` | view | optional | `view` |
| `plugin.readAsset` | `vilox plugin asset read` | `vilox_plugin_asset_read` | view | optional | `view` |
| `plugin.remove` | `vilox plugin remove` | — | — | optional | `policy.admin` |
| `policy.get` | `vilox policy get` | `vilox_policy_get` | view | required | `view` |
| `policy.update` | `vilox policy update` | — | — | required | `policy.admin` |
| `report.brief` | `vilox report brief` | `vilox_report_brief` | view | required | `view` |
| `report.close` | `vilox report close` | `vilox_report_close` | view | required | `view` |
| `report.export` | `vilox report export` | `vilox_report_export` | view | required | `view` |
| `report.exportClose` | `vilox report export-close` | `vilox_report_export_close` | view | required | `view` |
| `report.exportRead` | `vilox report export-read` | `vilox_report_export_read` | view | required | `view` |
| `report.get` | `vilox report get` | `vilox_report_get` | view | required | `view` |
| `report.open` | `vilox report open` | `vilox_report_open` | view | required | `view` |
| `report.renew` | `vilox report renew` | `vilox_report_renew` | view | required | `view` |
| `request.status` | `vilox request status` | `vilox_request_status` | view | optional | `view` |
| `run.cancel` | `vilox run cancel` | `vilox_run_cancel` | run | required | `run` |
| `run.cancelDevice` | `vilox run cancel-device` | `vilox_run_cancel_device` | run | required | `run` |
| `run.details` | `vilox run details` | `vilox_run_details` | view | required | `view` |
| `run.list` | `vilox run list` | `vilox_run_list` | view | required | `view` |
| `run.start` | `vilox run start` | `vilox_run_start` | run | required | `run` |
| `run.status` | `vilox run status` | `vilox_run_status` | view | required | `view` |
| `studio.page` | `vilox studio page` | `vilox_studio_page` | view | required | `view` |
| `studio.snapshot` | `vilox studio snapshot` | `vilox_studio_snapshot` | view | optional | `view` |
| `studio.status` | `vilox studio status` | `vilox_studio_status` | view | optional | `view` |
| `verification.report` | `vilox verification report` | `vilox_verification_report` | view | required | `view` |
| `verification.status` | `vilox verification status` | `vilox_verification_status` | view | required | `view` |
| `verification.submit` | `vilox verification submit` | `vilox_verification_submit` | run | required | `run` |
| `workspace.create` | `vilox workspace create` | — | — | optional | `policy.admin` |
| `workspace.list` | `vilox workspace list` | `vilox_workspace_list` | view | optional | `view` |
| `workspace.update` | `vilox workspace update` | — | — | required | `policy.admin` |
