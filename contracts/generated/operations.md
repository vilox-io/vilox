# Generated Vilox operation catalog

Source: `contracts/schema.json`. MCP names identify canonical tools; the declared project policy and delegated scope determine exposure. Empty entries are internal, require interactive approval, or are served by a local lifecycle command.

| Engine method | CLI | MCP | MCP policy | Workspace | Scope |
|---|---|---|---|---|---|
| `ai.lock.review` | `vilox ai lock review` | — | — | required | `run` |
| `attempt.op` | — | — | — | required | `attempt` |
| `auth.closeMcp` | — | — | — | optional | `view` |
| `auth.delegateDevice` | — | — | — | optional | `bootstrap.mcp` |
| `auth.delegateMcp` | — | — | — | required | `bootstrap.mcp` |
| `auth.delegateProgram` | — | — | — | required | `view` |
| `auth.revokeProgram` | — | — | — | required | `view` |
| `baseline.accept` | — | — | — | required | `policy.admin` |
| `baseline.export` | — | — | — | required | `view` |
| `baseline.import` | — | — | — | required | `policy.admin` |
| `case.collect` | `vilox test collect` | `vilox_test_run` | run | required | `run` |
| `case.exportTS` | `vilox test export` | `vilox_test_run` | view | required | `view` |
| `case.freeze` | `vilox test freeze` | `vilox_test_run` | freeze | required | `run` |
| `case.get` | — | `vilox_test_run` | view | required | `view` |
| `case.list` | — | `vilox_test_run` | view | required | `view` |
| `case.planDraft` | — | `vilox_test_run` | run | required | `run` |
| `case.prepareDraft` | `vilox test prepare-draft` | `vilox_test_run` | run | required | `run` |
| `case.qualify` | — | `vilox_test_run` | run | required | `run` |
| `case.save` | — | `vilox_test_run` | run | required | `run` |
| `case.tryDraft` | — | `vilox_test_run` | run | required | `run` |
| `coverage.get` | `vilox coverage get` | `vilox_test_run` | view | required | `view` |
| `coverage.import` | `vilox coverage import` | `vilox_test_run` | run | required | `run` |
| `coverage.list` | `vilox coverage list` | `vilox_test_run` | view | required | `view` |
| `coverage.preview` | `vilox coverage preview` | `vilox_test_run` | view | required | `view` |
| `debug.resume` | `vilox test debug-resume` | `vilox_test_run` | run | required | `run` |
| `debug.status` | `vilox test debug-status` | `vilox_test_run` | view | required | `view` |
| `device.alias` | `vilox devices alias` | — | — | required | `policy.admin` |
| `device.app.inspect` | `vilox app inspect` | `vilox_app` | view | optional | `view` |
| `device.app.install` | `vilox app install` | `vilox_app` | device | optional | `device.manage` |
| `device.app.launch` | `vilox app launch` | `vilox_app` | device | optional | `device.manage` |
| `device.app.list` | `vilox app list` | `vilox_app` | view | optional | `view` |
| `device.app.open-url` | `vilox app open-url` | `vilox_app` | device | optional | `device.manage` |
| `device.app.reconcile` | `vilox app reconcile` | `vilox_app` | device | optional | `device.manage` |
| `device.app.recovery.execute` | `vilox app recovery execute` | — | — | optional | `device.manage` |
| `device.app.recovery.plan` | `vilox app recovery plan` | `vilox_app` | view | optional | `view` |
| `device.app.releaseUnknown` | `vilox app release-unknown` | — | — | optional | `device.manage` |
| `device.app.sdk.call` | `vilox app sdk call` | `vilox_app` | device | required | `control.manual` |
| `device.app.sdk.close` | `vilox app sdk close` | `vilox_app` | device | required | `control.manual` |
| `device.app.sdk.connect` | `vilox app sdk connect` | `vilox_app` | device | required | `control.manual` |
| `device.app.sdk.reconcile` | `vilox app sdk reconcile` | `vilox_app` | device | required | `control.manual` |
| `device.app.terminate` | `vilox app terminate` | `vilox_app` | device | optional | `device.manage` |
| `device.app.uninstall` | `vilox app uninstall` | `vilox_app` | device | optional | `device.manage` |
| `device.candidates` | — | `vilox_devices` | view | optional | `view` |
| `device.closePreparationResources` | `vilox agent stop` | — | — | required | `policy.admin` |
| `device.connection.switchWireless` | `vilox devices connection switch-wireless` | — | — | required | `control.manual` |
| `device.diagnostics` | `vilox devices diagnostics` | `vilox_devices` | view | optional | `view` |
| `device.executorReplacement.execute` | `vilox agent replace` | — | — | required | `policy.admin` |
| `device.executorReplacement.get` | `vilox agent replacement-status` | — | — | required | `policy.admin` |
| `device.executorReplacement.plan` | `vilox agent replacement-plan` | — | — | required | `policy.admin` |
| `device.list` | `vilox devices` | `vilox_devices` | view | optional | `view` |
| `device.operation.get` | `vilox app status` | `vilox_app` | view | optional | `view` |
| `device.preparations` | `vilox agent status` | `vilox_devices` | view | required | `view` |
| `device.prepare` | `vilox agent install` | `vilox_devices` | device | required | `control.manual` |
| `device.readiness` | `vilox devices readiness` | `vilox_devices` | view | optional | `view` |
| `device.reattach` | `vilox devices reattach` | `vilox_devices` | device | required | `control.manual` |
| `device.resetExecution` | `vilox devices reset-execution` | `vilox_act` | device | required | `control.manual` |
| `device.route.close` | `vilox devices route close` | `vilox_devices` | device | required | `device.manage` |
| `device.route.create` | `vilox devices route create` | `vilox_devices` | device | required | `device.manage` |
| `device.route.get` | `vilox devices route get` | `vilox_devices` | device | required | `device.manage` |
| `device.route.list` | `vilox devices route list` | `vilox_devices` | device | required | `device.manage` |
| `device.wireless.connect` | `vilox devices wireless connect` | `vilox_devices` | device | required | `control.manual` |
| `device.wireless.discover` | `vilox devices wireless discover` | `vilox_devices` | view | optional | `view` |
| `device.wireless.pair` | `vilox devices wireless pair` | `vilox_devices` | device | required | `control.manual` |
| `engine.shutdownStatus` | — | — | — | optional | `view` |
| `engine.status` | — | — | — | optional | `view` |
| `engine.stop` | — | — | — | optional | `engine.manage` |
| `evidence.read` | — | `vilox_trace` | view | required | `view` |
| `explore.prepare` | `vilox explore prepare` | `vilox_explore` | run | required | `run` |
| `explore.start` | `vilox explore start` | `vilox_explore` | run | required | `run` |
| `goal.decide` | `vilox explore decide` | `vilox_explore` | run | required | `run` |
| `goal.get` | `vilox explore status` | `vilox_explore` | view | required | `view` |
| `input.get` | `vilox input get` | `vilox_act` | view | required | `view` |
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
| `network.authorize` | `vilox net capture authorize` | — | — | required | `network.manual` |
| `network.ca` | `vilox net capture ca` | `vilox_net_capture` | network | required | `network.manual` |
| `network.close` | `vilox net capture close` | `vilox_net_capture` | network | required | `network.manual` |
| `network.decodeFlow` | `vilox net capture decode` | `vilox_net_capture` | network | required | `network.manual` |
| `network.decodeProto` | — | — | — | required | `view` |
| `network.decodeStream.close` | `vilox net capture stream close` | `vilox_net_capture` | network | required | `network.manual` |
| `network.decodeStream.open` | `vilox net capture stream open` | `vilox_net_capture` | network | required | `network.manual` |
| `network.decodeStream.read` | `vilox net capture stream read` | `vilox_net_capture` | view | required | `view` |
| `network.decoder.context.create` | `vilox net capture context create` | `vilox_net_capture` | network | required | `network.manual` |
| `network.decoder.context.delete` | `vilox net capture context delete` | `vilox_net_capture` | network | required | `network.manual` |
| `network.decoder.context.list` | `vilox net capture context list` | `vilox_net_capture` | view | required | `view` |
| `network.decoders` | `vilox net capture decoders` | `vilox_net_capture` | view | required | `view` |
| `network.environment` | `vilox net capture environment` | `vilox_net_capture` | view | required | `view` |
| `network.flowRead` | `vilox net capture read` | `vilox_net_capture` | view | required | `view` |
| `network.flows` | `vilox net capture flows` | `vilox_net_capture` | view | required | `view` |
| `network.labCertificate` | — | — | — | optional | `engine.manage` |
| `network.materials` | `vilox net capture materials` | `vilox_net_capture` | view | required | `view` |
| `network.mockState.get` | `vilox net mock status` | `vilox_net_mock` | view | required | `view` |
| `network.mockState.reset` | `vilox net mock reset` | `vilox_net_mock` | network | required | `network.manual` |
| `network.open` | `vilox net capture start` | `vilox_net_capture` | network | required | `network.manual` |
| `network.prepare` | `vilox net capture prepare` | `vilox_net_capture` | network | required | `network.manual` |
| `network.prepareRoute` | `vilox net capture prepare-route` | `vilox_net_capture` | network | required | `network.manual` |
| `network.recording.export` | `vilox net recording export` | `vilox_net_capture` | view | required | `view` |
| `network.review` | `vilox net capture review` | `vilox_net_capture` | network | required | `network.manual` |
| `network.route` | `vilox net capture route` | `vilox_net_capture` | view | required | `view` |
| `network.rules.save` | `vilox net mock save` | `vilox_net_mock` | network | required | `network.manual` |
| `network.snapshot` | `vilox net capture snapshot` | `vilox_net_capture` | network | required | `network.manual` |
| `network.snapshotFlows` | `vilox net capture snapshot-flows` | `vilox_net_capture` | view | required | `view` |
| `network.snapshotInfo` | `vilox net capture snapshot-info` | `vilox_net_capture` | view | required | `view` |
| `network.snapshots` | `vilox net capture snapshots` | `vilox_net_capture` | view | required | `view` |
| `network.status` | `vilox net capture status` | `vilox_net_capture` | view | required | `view` |
| `network.streamChunks` | `vilox net capture stream-chunks` | `vilox_net_capture` | view | required | `view` |
| `network.testSession.rebind` | `vilox net test-session rebind` | — | — | required | `network.manual` |
| `network.testSession.start` | `vilox net test-session start` | — | — | required | `network.manual` |
| `network.testSession.stop` | `vilox net test-session stop` | — | — | required | `network.manual` |
| `network.testSessions` | `vilox net test-sessions` | `vilox_net_capture` | view | required | `view` |
| `network.verify` | `vilox net capture verify` | `vilox_net_capture` | network | required | `network.manual` |
| `plugin.copyAsset` | — | — | — | required | `run` |
| `plugin.createCase` | — | — | — | required | `run` |
| `plugin.deviceBridges` | `vilox plugin bridges` | `vilox_config` | view | required | `view` |
| `plugin.enable` | `vilox plugin enable` | — | — | optional | `policy.admin` |
| `plugin.install` | `vilox plugin install` | — | — | optional | `policy.admin` |
| `plugin.list` | `vilox plugin list` | `vilox_config` | view | optional | `view` |
| `plugin.readAsset` | — | — | — | optional | `view` |
| `plugin.remove` | `vilox plugin remove` | — | — | optional | `policy.admin` |
| `policy.get` | `vilox config policy` | `vilox_config` | view | required | `view` |
| `policy.update` | `vilox config policy-set` | — | — | required | `policy.admin` |
| `recording.input` | — | `vilox_recording` | device | required | `control.manual` |
| `recording.start` | — | `vilox_recording` | device | required | `control.manual` |
| `recording.status` | — | `vilox_recording` | device | required | `control.manual` |
| `recording.stop` | — | `vilox_recording` | device | required | `control.manual` |
| `report.brief` | `vilox trace brief` | `vilox_trace` | view | required | `view` |
| `report.close` | — | `vilox_trace` | view | required | `view` |
| `report.export` | `vilox trace export` | `vilox_trace` | view | required | `view` |
| `report.exportClose` | — | `vilox_trace` | view | required | `view` |
| `report.exportRead` | — | `vilox_trace` | view | required | `view` |
| `report.get` | `vilox trace show` | `vilox_trace` | view | required | `view` |
| `report.open` | — | `vilox_trace` | view | required | `view` |
| `report.renew` | — | `vilox_trace` | view | required | `view` |
| `request.status` | `vilox inspect request` | `vilox_act` | view | optional | `view` |
| `run.assign` | `vilox test assign` | `vilox_test_run` | run | required | `run` |
| `run.cancel` | `vilox test cancel` | `vilox_test_run` | run | required | `run` |
| `run.cancelDevice` | `vilox test cancel-device` | `vilox_test_run` | run | required | `run` |
| `run.details` | `vilox test details` | `vilox_test_run` | view | required | `view` |
| `run.list` | `vilox test list` | `vilox_test_run` | view | required | `view` |
| `run.start` | — | `vilox_test_run` | run | required | `run` |
| `run.status` | `vilox test status` | `vilox_test_run` | view | required | `view` |
| `run.trace` | — | `vilox_trace` | view | required | `view` |
| `run.triage` | `vilox trace triage` | `vilox_trace` | run | required | `run` |
| `studio.history.blockers` | `vilox history blockers` | — | — | required | `view` |
| `studio.history.delete` | `vilox history delete` | — | — | required | `policy.admin` |
| `studio.page` | `vilox history list` | — | — | required | `view` |
| `studio.resources.page` | `vilox resources list` | — | — | required | `view` |
| `studio.snapshot` | — | — | — | optional | `view` |
| `studio.status` | — | — | — | optional | `view` |
| `verification.report` | — | `vilox_test_run` | view | required | `view` |
| `verification.status` | — | `vilox_test_run` | view | required | `view` |
| `verification.submit` | — | `vilox_test_run` | run | required | `run` |
| `workspace.create` | `vilox workspace create` | — | — | optional | `policy.admin` |
| `workspace.fileRead` | — | — | — | required | `view` |
| `workspace.files` | — | — | — | required | `view` |
| `workspace.list` | `vilox workspace list` | `vilox_workspace` | view | optional | `view` |
| `workspace.retire` | `vilox workspace retire` | — | — | required | `policy.admin` |
| `workspace.update` | `vilox workspace update` | — | — | required | `policy.admin` |
