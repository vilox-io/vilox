# 无界面执行入口

构建：`npm run build:ts && npm run build:network`。设备助手需要单独安装并授权，命令不会自动修改无障碍、证书或系统代理。

确定性用例：

```sh
node dist/cli.js case validate --file examples/regression/search-page.json
node dist/cli.js run --file suite.json --device SERIAL --output /absolute/new-run-directory
```

该示例要求设备已经处于哔哩哔哩搜索页，只验证搜索框；不能当作广告业务验收。完整用例必须包含来源明确的 `checks`。回归由 Playwright Test 公共 fixture/reporter 执行，不启动浏览器或工作台。同一 worker 复用设备会话；`--devices SERIAL1,SERIAL2` 对不同设备分片，一台设备只有一个写者。并行用例必须可以独立初始化，不能依赖其他设备上的前序 case。

可选 Jev：

```sh
node dist/cli.js run --file goal-suite.json --device SERIAL --agent jev
```

仅此模式读取进程环境中的 `TYPESAFE_API_KEY` 和可选 `TYPESAFE_MODEL`；不要把密钥写进 case。case 使用 `goal`、明确的 `texts` 和 `maxDecisions`，同时仍必须提供独立 `checks`。默认 `--agent off` 不请求模型。上游源码与改动见 `services/strategies/jev/PROVENANCE.md`。

入口顺序是显式步骤、可选目标执行、独立断言。模型 DONE 不代表通过；截断观察、超时或动作派发结果不明不会被报告为通过。结果包括 suite 哈希、设备、观察引用、动作回执、决策轨迹和报告。这里尚未接通网络断言、自然语言需求到独立预期的生成、GPT 视觉策略和工作台任务页，不应宣称完整广告回归系统已完成。

退出码：0 通过，1 断言失败，2 条件缺失或拒绝，3 结果不确定，4 取消。未知动作先查回执，不能盲目重复。
