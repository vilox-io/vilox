# Changelog

本仓库在 2026-12 月完成了一次整体重建。重建前的实现（独立 Service、
Wright/Inspector/Explorer、回放、Mock admission、设备租约恢复、远程 Hub 等）
已整体删除，不再存在；那段历史不描述当前产品，本文件不再记录。当前架构、
状态模型和行为边界以 `AGENTS.md` 与 `contracts/schema.json` 为准。

## 1.1.1 (2026-10-24)

- CLI 插件子进程与用例 worker 走同一套归属进程组的生命周期，随批次结束回收。
- 插件版本的选择与绑定随安装/移除原子完成。
- 协议不变；native release build number 为 4。
