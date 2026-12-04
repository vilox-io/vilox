# Vilox 上游源码研究档案

> 本目录只保留固定提交、明确选读范围的公开上游源码研究和许可边界。它不是当前产品说明，也不代表研究结论已经进入产品。带日期的实现进度和实验验收记录已经移除；当前定位、命令和机制见 [根 README](../../README.md)。

| 内容 | 文档 |
| --- | --- |
| 公开仓库、固定版本和许可边界 | [来源清单](OPEN-SOURCE-INVENTORY.md) · [原始登记](OPEN-SOURCE-INVENTORY.json) |
| Android、iOS、HarmonyOS 执行机制的上游对照 | [执行机制研究](EXECUTION-MECHANISMS-20261022.md) · [固定来源](EXECUTION-MECHANISMS-20261022.sources.json) |
| 上游设备控制、网络、视觉与测试框架的逐项源码复盘 | [Parent B](PARENT-RESEARCH-B.md) |
| 协议、断言、流量和测试生命周期的补充复核 | [Parent 支撑源复核](PARENT-SUPPORTING-SOURCE-REVIEW.md) |
| agent-device、设备占用和上游调用链复盘 | [Pi A2](PI-RESEARCH-A2.md) |
| 移动执行、benchmark、模型和许可的补充发现 | [Pi C2](PI-RESEARCH-C2.md) |
| Pi 报告的父级集成复核 | [Parent C 复核](parent-review-C.md) |
| WDA 原生完成回调的额外反例 | [Parent 原生完成说明](PARENT-NATIVE-COMPLETION-NOTE.md) |
| 来源范围、错误和更正 | [来源更正](SOURCE-ERRATA.md) |
| 用户历史会话中出现过的项目引用 | [用户项目引用](USER-PROJECT-HISTORY.md) |
| go-ios 固定版本的依赖边界 | [依赖说明](DEPENDENCY-SOURCE-NOTE.md) |

这些材料只覆盖所列提交和实际读过的调用链。取回源码、读过实现、决定参考和验证产品行为是不同事实；材料中的上游机制不自动成为 Vilox 当前实现。后续如新增同类研究，应保留固定提交、文件范围和许可边界，不再把实现进度记录放回本目录。
