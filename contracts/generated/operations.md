# Generated Vilox operation catalog

Source: `contracts/schema.json`. MCP names identify canonical tools. A dash means the method has no mapping in that column. For example, Studio handles local input, and operator approvals are excluded from MCP.

| Engine method | CLI | MCP | MCP policy | Workspace | Scope |
|---|---|---|---|---|---|
| `agent.approve` | `vilox agent approve` | — | — | optional | `run` |
| `agent.cancel` | `vilox agent cancel` | `vilox_agent` | run | optional | `run` |
| `agent.create` | `vilox agent create` | `vilox_agent` | run | required | `run` |
| `agent.demonstrate` | `vilox agent demonstrate` | `vilox_agent` | run | optional | `run` |
| `agent.draft` | `vilox agent draft` | `vilox_agent` | view | required | `view` |
| `agent.evidence` | `vilox agent evidence` | `vilox_agent` | device | required | `control.manual` |
| `agent.get` | `vilox agent get` | `vilox_agent` | view | optional | `view` |
| `agent.history` | `vilox agent history` | `vilox_agent` | view | optional | `view` |
| `agent.list` | `vilox agent list` | `vilox_agent` | view | optional | `view` |
| `agent.localInput` | — | — | — | optional | `run` |
| `agent.message` | `vilox agent message` | `vilox_agent` | run | optional | `run` |
| `agent.step` | `vilox agent step` | `vilox_agent` | run | optional | `run` |
| `agent.update` | `vilox agent update` | `vilox_agent` | run | optional | `run` |
| `app.install` | `vilox app install` | `vilox_app` | device | required | `device.manage` |
| `app.launch` | `vilox app launch` | `vilox_app` | device | required | `device.manage` |
| `app.list` | `vilox app list` | `vilox_app` | device | required | `device.manage` |
| `app.stop` | `vilox app stop` | `vilox_app` | device | required | `device.manage` |
| `app.uninstall` | `vilox app uninstall` | `vilox_app` | device | required | `device.manage` |
| `attempt.op` | — | — | — | required | `attempt` |
| `capture.ca` | `vilox capture ca` | `vilox_capture` | network | required | `network.manual` |
| `capture.clear` | `vilox capture clear` | `vilox_capture` | network | required | `network.manual` |
| `capture.flow` | `vilox capture flow` | `vilox_capture` | network | required | `network.manual` |
| `capture.flows` | `vilox capture flows` | `vilox_capture` | network | required | `network.manual` |
| `capture.start` | `vilox capture start` | `vilox_capture` | network | required | `network.manual` |
| `capture.stop` | `vilox capture stop` | `vilox_capture` | network | required | `network.manual` |
| `case.check` | `vilox case check` | `vilox_case` | view | required | `view` |
| `case.delete` | `vilox case delete` | `vilox_case` | run | required | `run` |
| `case.history` | `vilox case history` | `vilox_case` | view | required | `view` |
| `case.list` | `vilox case list` | `vilox_case` | view | optional | `view` |
| `case.qualify` | `vilox case qualify` | `vilox_case` | run | required | `run` |
| `case.read` | `vilox case read` | `vilox_case` | view | required | `view` |
| `case.record.get` | `vilox case record get` | `vilox_case` | view | required | `view` |
| `case.record.start` | `vilox case record start` | `vilox_case` | device | required | `control.manual` |
| `case.record.stop` | `vilox case record stop` | `vilox_case` | run | required | `run` |
| `case.reference` | `vilox case reference` | `vilox_case` | run | required | `run` |
| `case.save` | `vilox case save` | `vilox_case` | run | required | `run` |
| `catalog.apply` | `vilox catalog apply` | `vilox_catalog` | view | required | `view` |
| `catalog.caseSource.get` | `vilox catalog case-source get` | `vilox_catalog` | view | required | `view` |
| `catalog.caseSource.set` | `vilox catalog case-source set` | `vilox_catalog` | view | required | `view` |
| `catalog.check` | `vilox catalog check` | `vilox_catalog` | view | required | `view` |
| `catalog.get` | `vilox catalog get` | `vilox_catalog` | view | required | `view` |
| `catalog.list` | `vilox catalog list` | `vilox_catalog` | view | required | `view` |
| `catalog.plan` | `vilox catalog plan` | `vilox_catalog` | view | required | `view` |
| `catalog.publishStatus` | `vilox catalog publish-status` | `vilox_catalog` | view | required | `view` |
| `catalog.referenceChanges` | `vilox catalog reference-changes` | `vilox_catalog` | view | required | `view` |
| `catalog.source.add` | `vilox catalog source add` | `vilox_catalog` | view | required | `view` |
| `catalog.source.preview` | `vilox catalog source preview` | `vilox_catalog` | view | required | `view` |
| `catalog.source.remove` | `vilox catalog source remove` | `vilox_catalog` | view | required | `view` |
| `catalog.sources` | `vilox catalog sources` | `vilox_catalog` | view | required | `view` |
| `context.publish` | `vilox context publish` | — | — | required | `view` |
| `context.read` | `vilox context read` | `vilox_context` | view | required | `view` |
| `context.search` | `vilox context search` | `vilox_context` | view | required | `view` |
| `context.sources` | `vilox context sources` | `vilox_context` | view | required | `view` |
| `device.act` | `vilox device act` | `vilox_device` | device | required | `control.manual` |
| `device.connect` | `vilox device connect` | `vilox_device` | device | optional | `device.manage` |
| `device.discover` | `vilox device discover` | `vilox_device` | device | optional | `device.manage` |
| `device.groups` | `vilox device groups` | `vilox_device` | device | optional | `device.manage` |
| `device.list` | `vilox device list` | `vilox_device` | device | optional | `device.manage` |
| `device.logs` | `vilox device logs` | `vilox_device` | device | required | `control.manual` |
| `device.observe` | `vilox device observe` | `vilox_device` | device | required | `control.manual` |
| `device.prepare` | `vilox device prepare` | `vilox_device` | device | required | `device.manage` |
| `device.rename` | `vilox device rename` | `vilox_device` | device | optional | `device.manage` |
| `device.screen` | `vilox device screen` | `vilox_device` | device | required | `control.manual` |
| `engine.events` | `vilox engine events` | — | — | optional | `view` |
| `engine.status` | `vilox engine status` | `vilox_engine` | view | optional | `view` |
| `engine.stop` | `vilox engine stop` | `vilox_engine` | view | optional | `view` |
| `engine.storageCleanup` | `vilox engine storage-cleanup` | `vilox_engine` | view | optional | `view` |
| `engine.storageSet` | `vilox engine storage-set` | `vilox_engine` | view | optional | `view` |
| `engine.storageStatus` | `vilox engine storage-status` | `vilox_engine` | view | optional | `view` |
| `engine.update` | `vilox engine update` | `vilox_engine` | view | optional | `view` |
| `engine.updateStatus` | `vilox engine update-status` | `vilox_engine` | view | optional | `view` |
| `env.get` | `vilox env get` | `vilox_env` | view | required | `view` |
| `env.hosts` | `vilox env hosts` | `vilox_env` | network | required | `network.manual` |
| `env.set` | `vilox env set` | `vilox_env` | network | required | `network.manual` |
| `env.vars.get` | `vilox env vars get` | `vilox_env` | view | required | `view` |
| `env.vars.resolve` | `vilox env vars resolve` | — | — | required | `view` |
| `env.vars.set` | `vilox env vars set` | `vilox_env` | view | required | `view` |
| `lab.install` | `vilox lab install` | `vilox_workspace` | view | optional | `view` |
| `mock.delete` | `vilox mock delete` | `vilox_mock` | network | required | `network.manual` |
| `mock.fromFlow` | `vilox mock from-flow` | `vilox_mock` | network | required | `network.manual` |
| `mock.list` | `vilox mock list` | `vilox_mock` | network | required | `network.manual` |
| `mock.save` | `vilox mock save` | `vilox_mock` | network | required | `network.manual` |
| `mock.scene` | `vilox mock scene` | `vilox_mock` | network | required | `network.manual` |
| `mock.select` | `vilox mock select` | `vilox_mock` | network | required | `network.manual` |
| `model.get` | `vilox model get` | `vilox_model` | view | required | `view` |
| `model.probe` | `vilox model probe` | `vilox_model` | view | required | `view` |
| `model.set` | `vilox model set` | `vilox_model` | view | required | `view` |
| `plugin.account.bind` | `vilox plugin account bind` | — | — | required | `engine.manage` |
| `plugin.account.list` | `vilox plugin account list` | — | — | required | `engine.manage` |
| `plugin.account.remove` | `vilox plugin account remove` | — | — | required | `engine.manage` |
| `plugin.account.save` | `vilox plugin account save` | — | — | required | `engine.manage` |
| `plugin.enable` | `vilox plugin enable` | `vilox_plugin` | view | required | `view` |
| `plugin.install` | `vilox plugin install` | — | — | required | `view` |
| `plugin.invoke` | `vilox plugin invoke` | `vilox_plugin` | view | required | `view` |
| `plugin.list` | `vilox plugin list` | `vilox_plugin` | view | required | `view` |
| `plugin.providers` | `vilox plugin providers` | `vilox_plugin` | view | required | `view` |
| `plugin.remove` | `vilox plugin remove` | `vilox_plugin` | view | required | `view` |
| `plugin.select` | `vilox plugin select` | `vilox_plugin` | view | required | `view` |
| `plugin.settings.get` | `vilox plugin settings get` | `vilox_plugin` | view | required | `view` |
| `plugin.settings.set` | `vilox plugin settings set` | `vilox_plugin` | view | required | `view` |
| `run.cancel` | `vilox run cancel` | `vilox_run` | run | optional | `run` |
| `run.diagnose` | `vilox run diagnose` | `vilox_run` | view | optional | `view` |
| `run.export` | `vilox run export` | `vilox_run` | view | optional | `view` |
| `run.get` | `vilox run get` | `vilox_run` | view | optional | `view` |
| `run.impact` | `vilox run impact` | `vilox_run` | view | required | `view` |
| `run.import` | `vilox run import` | `vilox_run` | run | required | `run` |
| `run.list` | `vilox run list` | `vilox_run` | view | optional | `view` |
| `run.manage` | `vilox run manage` | `vilox_run` | run | required | `run` |
| `run.pause` | `vilox run pause` | `vilox_run` | run | optional | `run` |
| `run.preflight` | `vilox run preflight` | `vilox_run` | view | required | `view` |
| `run.quality` | `vilox run quality` | `vilox_run` | view | required | `view` |
| `run.report` | `vilox run report` | `vilox_run` | view | optional | `view` |
| `run.rerun` | `vilox run rerun` | `vilox_run` | run | optional | `run` |
| `run.resume` | `vilox run resume` | `vilox_run` | run | optional | `run` |
| `run.review` | `vilox run review` | `vilox_run` | run | required | `run` |
| `run.reviews` | `vilox run reviews` | `vilox_run` | view | required | `view` |
| `run.start` | `vilox run start` | `vilox_run` | run | required | `run` |
| `run.triage` | `vilox run triage` | `vilox_run` | view | optional | `view` |
| `service.install` | `vilox service install` | — | — | optional | `view` |
| `service.status` | `vilox service status` | — | — | optional | `view` |
| `service.uninstall` | `vilox service uninstall` | — | — | optional | `view` |
| `task.get` | `vilox task get` | `vilox_task` | view | required | `view` |
| `task.list` | `vilox task list` | `vilox_task` | view | required | `view` |
| `task.plan` | `vilox task plan` | `vilox_task` | run | required | `run` |
| `task.start` | `vilox task start` | `vilox_task` | run | required | `run` |
| `workspace.create` | `vilox workspace create` | `vilox_workspace` | view | optional | `view` |
| `workspace.export` | `vilox workspace export` | `vilox_workspace` | view | optional | `view` |
| `workspace.import` | `vilox workspace import` | `vilox_workspace` | view | optional | `view` |
| `workspace.list` | `vilox workspace list` | `vilox_workspace` | view | optional | `view` |
| `workspace.preview` | `vilox workspace preview` | `vilox_workspace` | view | optional | `view` |
| `workspace.remove` | `vilox workspace remove` | `vilox_workspace` | view | optional | `view` |
| `workspace.reveal` | `vilox workspace reveal` | `vilox_workspace` | view | optional | `view` |
| `workspace.setDataScope` | `vilox workspace set-data-scope` | — | — | required | `control.manual` |
| `workspace.update` | `vilox workspace update` | `vilox_workspace` | view | optional | `view` |
