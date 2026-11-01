# Generated Vilox operation catalog

Source: `contracts/schema.json`. MCP names identify canonical tools; the declared project policy and delegated scope determine exposure. Empty entries are internal, require interactive approval, or are served by a local lifecycle command.

| Engine method | CLI | MCP | MCP policy | Workspace | Scope |
|---|---|---|---|---|---|
| `attempt.op` | — | — | — | required | `attempt` |
| `auth.closeMcp` | — | — | — | optional | `view` |
| `auth.delegateDevice` | — | — | — | optional | `bootstrap.mcp` |
| `auth.delegateMcp` | — | — | — | required | `bootstrap.mcp` |
| `auth.delegateProgram` | — | — | — | required | `view` |
| `auth.revokeProgram` | — | — | — | required | `view` |
| `baseline.accept` | — | — | — | required | `policy.admin` |
| `case.collect` | `vilox test collect` | `vilox_test_run` | run | required | `run` |
| `case.exportTS` | `vilox test export` | `vilox_test_run` | view | required | `view` |
| `case.freeze` | `vilox test freeze` | `vilox_test_run` | freeze | required | `run` |
| `case.get` | — | `vilox_test_run` | view | required | `view` |
| `case.list` | — | `vilox_test_run` | view | required | `view` |
| `case.planDraft` | — | `vilox_test_run` | run | required | `run` |
| `case.qualify` | — | `vilox_test_run` | run | required | `run` |
| `case.save` | — | `vilox_test_run` | run | required | `run` |
| `case.tryDraft` | — | `vilox_test_run` | run | required | `run` |
| `device.alias` | `vilox devices alias` | — | — | required | `policy.admin` |
| `device.app.install` | `vilox app install` | `vilox_app` | device | optional | `device.manage` |
| `device.app.launch` | `vilox app launch` | `vilox_app` | device | optional | `device.manage` |
| `device.app.list` | `vilox app list` | `vilox_app` | view | optional | `view` |
| `device.app.open-url` | `vilox app open-url` | `vilox_app` | device | optional | `device.manage` |
| `device.app.reconcile` | `vilox app reconcile` | `vilox_app` | device | optional | `device.manage` |
| `device.app.recovery.execute` | `vilox app recovery execute` | — | — | optional | `device.manage` |
| `device.app.recovery.plan` | `vilox app recovery plan` | `vilox_app` | view | optional | `view` |
| `device.app.releaseUnknown` | `vilox app release-unknown` | — | — | optional | `device.manage` |
| `device.app.terminate` | `vilox app terminate` | `vilox_app` | device | optional | `device.manage` |
| `device.app.uninstall` | `vilox app uninstall` | `vilox_app` | device | optional | `device.manage` |
| `device.candidates` | — | `vilox_devices` | view | optional | `view` |
| `device.closePreparationResources` | `vilox agent stop` | — | — | required | `policy.admin` |
| `device.connectWireless` | `vilox devices connect` | — | — | required | `control.manual` |
| `device.diagnostics` | `vilox devices diagnostics` | `vilox_devices` | view | optional | `view` |
| `device.list` | `vilox devices` | `vilox_devices` | view | optional | `view` |
| `device.operation.get` | `vilox app status` | `vilox_app` | view | optional | `view` |
| `device.preparations` | `vilox agent status` | `vilox_devices` | view | required | `view` |
| `device.prepare` | `vilox agent install` | `vilox_devices` | device | required | `control.manual` |
| `device.readiness` | `vilox devices readiness` | `vilox_devices` | view | optional | `view` |
| `device.reattach` | `vilox devices reattach` | `vilox_devices` | device | required | `control.manual` |
| `device.resetExecution` | — | `vilox_act` | device | required | `control.manual` |
| `device.route.close` | — | — | — | required | `device.manage` |
| `device.route.create` | — | — | — | required | `device.manage` |
| `device.route.get` | — | — | — | required | `device.manage` |
| `device.route.list` | — | — | — | required | `device.manage` |
| `engine.shutdownStatus` | — | — | — | optional | `view` |
| `engine.status` | — | — | — | optional | `view` |
| `engine.stop` | — | — | — | optional | `engine.manage` |
| `evidence.read` | — | `vilox_trace` | view | required | `view` |
| `explore.start` | `vilox explore start` | `vilox_explore` | run | required | `run` |
| `goal.decide` | `vilox explore decide` | `vilox_explore` | run | required | `run` |
| `goal.get` | `vilox explore status` | `vilox_explore` | view | required | `view` |
| `input.reconcile` | — | `vilox_act` | device | required | `control.manual` |
| `manual.action` | — | `vilox_act` | device | required | `control.manual` |
| `manual.close` | — | `vilox_screen` | device | required | `control.manual` |
| `manual.collect` | — | `vilox_assert` | device | required | `control.manual` |
| `manual.input` | — | — | — | required | `control.manual` |
| `manual.observe` | — | `vilox_screen` | device | required | `control.manual` |
| `manual.open` | — | `vilox_screen` | device | required | `control.manual` |
| `manual.renew` | — | `vilox_screen` | device | required | `control.manual` |
| `manual.scroll` | — | `vilox_act` | device | required | `control.manual` |
| `manual.stop` | — | `vilox_screen` | device | required | `control.manual` |
| `manual.wait` | — | `vilox_assert` | device | required | `control.manual` |
| `media.close` | — | — | — | required | `control.manual` |
| `media.open` | — | — | — | required | `control.manual` |
| `model.configure` | `vilox config model-set` | — | — | required | `policy.admin` |
| `model.get` | `vilox config model` | `vilox_config` | view | required | `view` |
| `model.review` | — | `vilox_config` | run | required | `run` |
| `network.apply` | `vilox net mock apply` | `vilox_net_mock` | network | required | `network.manual` |
| `network.ca` | `vilox net capture ca` | `vilox_net_capture` | network | required | `network.manual` |
| `network.close` | `vilox net capture close` | `vilox_net_capture` | network | required | `network.manual` |
| `network.decodeFlow` | `vilox net capture decode` | `vilox_net_capture` | network | required | `network.manual` |
| `network.decodeProto` | — | — | — | required | `view` |
| `network.decoders` | `vilox net capture decoders` | `vilox_net_capture` | view | required | `view` |
| `network.flowRead` | `vilox net capture read` | `vilox_net_capture` | view | required | `view` |
| `network.flows` | `vilox net capture flows` | `vilox_net_capture` | view | required | `view` |
| `network.mockState.get` | `vilox net mock status` | `vilox_net_mock` | view | required | `view` |
| `network.mockState.reset` | `vilox net mock reset` | `vilox_net_mock` | network | required | `network.manual` |
| `network.open` | `vilox net capture start` | `vilox_net_capture` | network | required | `network.manual` |
| `network.prepareRoute` | `vilox net capture prepare-route` | `vilox_net_capture` | network | required | `network.manual` |
| `network.resume` | `vilox net capture resume` | `vilox_net_capture` | network | required | `network.manual` |
| `network.review` | `vilox net capture review` | `vilox_net_capture` | network | required | `network.manual` |
| `network.route` | `vilox net capture route` | `vilox_net_capture` | view | required | `view` |
| `network.rules.save` | `vilox net mock save` | `vilox_net_mock` | network | required | `network.manual` |
| `network.snapshot` | `vilox net capture snapshot` | `vilox_net_capture` | network | required | `network.manual` |
| `network.snapshotFlows` | `vilox net capture snapshot-flows` | `vilox_net_capture` | view | required | `view` |
| `network.snapshotInfo` | `vilox net capture snapshot-info` | `vilox_net_capture` | view | required | `view` |
| `network.snapshots` | `vilox net capture snapshots` | `vilox_net_capture` | view | required | `view` |
| `network.status` | `vilox net capture status` | `vilox_net_capture` | view | required | `view` |
| `network.streamChunks` | `vilox net capture stream-chunks` | `vilox_net_capture` | view | required | `view` |
| `plugin.copyAsset` | — | — | — | required | `run` |
| `plugin.createCase` | — | — | — | required | `run` |
| `plugin.enable` | `vilox plugin enable` | — | — | optional | `policy.admin` |
| `plugin.install` | `vilox plugin install` | — | — | optional | `policy.admin` |
| `plugin.list` | `vilox plugin list` | `vilox_config` | view | optional | `view` |
| `plugin.readAsset` | — | — | — | optional | `view` |
| `plugin.remove` | `vilox plugin remove` | — | — | optional | `policy.admin` |
| `policy.get` | `vilox config policy` | `vilox_config` | view | required | `view` |
| `policy.update` | `vilox config policy-set` | — | — | required | `policy.admin` |
| `report.brief` | `vilox trace brief` | `vilox_trace` | view | required | `view` |
| `report.close` | — | `vilox_trace` | view | required | `view` |
| `report.export` | `vilox trace export` | `vilox_trace` | view | required | `view` |
| `report.exportClose` | — | `vilox_trace` | view | required | `view` |
| `report.exportRead` | — | `vilox_trace` | view | required | `view` |
| `report.get` | `vilox trace show` | `vilox_trace` | view | required | `view` |
| `report.open` | — | `vilox_trace` | view | required | `view` |
| `report.renew` | — | `vilox_trace` | view | required | `view` |
| `request.status` | `vilox inspect request` | `vilox_act` | view | optional | `view` |
| `run.cancel` | `vilox test cancel` | `vilox_test_run` | run | required | `run` |
| `run.cancelDevice` | `vilox test cancel-device` | `vilox_test_run` | run | required | `run` |
| `run.details` | `vilox test details` | `vilox_test_run` | view | required | `view` |
| `run.list` | `vilox test list` | `vilox_test_run` | view | required | `view` |
| `run.start` | — | `vilox_test_run` | run | required | `run` |
| `run.status` | `vilox test status` | `vilox_test_run` | view | required | `view` |
| `studio.page` | — | — | — | required | `view` |
| `studio.snapshot` | — | — | — | optional | `view` |
| `studio.status` | — | — | — | optional | `view` |
| `verification.report` | — | `vilox_test_run` | view | required | `view` |
| `verification.status` | — | `vilox_test_run` | view | required | `view` |
| `verification.submit` | — | `vilox_test_run` | run | required | `run` |
| `workspace.create` | `vilox workspace create` | — | — | optional | `policy.admin` |
| `workspace.list` | `vilox workspace list` | `vilox_workspace` | view | optional | `view` |
| `workspace.update` | `vilox workspace update` | — | — | required | `policy.admin` |
