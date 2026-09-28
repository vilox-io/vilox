# AndroidWorld 本地基准试验

当前试验使用 `AndroidWorldAvd`（Pixel 6、Android 13 / API 33、Google APIs、ARM64，`emulator-5554`）和独立的 Python **3.12.14** 虚拟环境。AndroidWorld 源码固定在 `e3fea3ccc69787570e282c99573298f1c3019a34`。它不使用哔哩哔哩真机或业务数据。

AndroidWorld 的任务负责初始化和最终 `is_successful` 评分；MTest 的 Codex 宿主收到自然语言目标、目标 App 和诊断检查，通过 MTest 设备工具操作，不读取官方评分实现。运行中优先使用 MTest Device Helper 取语义树，失败会记录降级；评分前切回 AndroidWorld Accessibility Forwarder 并刷新环境。助手必须事先在模拟器系统设置中获得无障碍授权。脚本保存每次任务的官方前后奖励、MTest 状态、动作数、错误及评分前耗时。MTest 冻结检查仅用于诊断，不代替官方奖励。

已完成的首批 smoke（随机种子 30、每任务 1 组参数；当前 checkout 的官方 `android_world` registry 有 116 项）：

| 官方任务 | 官方运行前 → 运行后 | MTest 已派发动作 | 评分前耗时 |
| --- | --- | ---: | ---: |
| `ClockStopWatchRunning` | 0.0 → 1.0 | 2 | 97.12 秒 |
| `ClockStopWatchPausedVerify` | 0.0 → 1.0 | 3 | 98.38 秒 |
| `ClockTimerEntry` | 0.0 → 1.0 | 5 | 104.69 秒 |
| `ContactsAddContact` | 0.0 → 1.0 | 14 | 186.23 秒 |
| `MarkorCreateNote` | 0.0 → **0.0** | 23 | 398.68 秒 |

本地原始记录分别在 `artifacts/androidworld-clock-smoke-2.json`、`artifacts/androidworld-clock-paused.json`、`artifacts/androidworld-clock-timer.json`、`artifacts/androidworld-contacts-3.json` 和 `artifacts/androidworld-markor.json`。修正服务重绑后又复跑秒表，官方奖励仍为 1.0（`artifacts/androidworld-clock-rerun.json`，102.81 秒）。**5 个不同任务中 4 个得到官方 1.0**，不是 AndroidWorld 全套分数，更不能证明达到 Artemis 或 99.1%。

失败也保留：首次秒表试验的 MTest 自评为通过，但官方奖励为 **0.0**；反复使用系统 `uiautomator dump` 会让动态秒表界面和官方无障碍读取失稳（`artifacts/androidworld-clock-smoke.json`）。Contacts 前两次被未完成的系统通知权限引导与助手说明页干扰，奖励为 0.0（`artifacts/androidworld-contacts.json`、`artifacts/androidworld-contacts-2.json`）；在隔离模拟器给 Contacts 一次性授予通知权限、取消启动助手说明页后，第三次通过。Markor 的 MTest 自评为通过，官方奖励仍为 **0.0**：创建前的截图显示所在目录为 `/storage/emulated/0/Documents`，而官方文件检查指向 `/storage/emulated/0/Documents/Markor`。这说明同名内容的 UI 证据没有证明文件位于评分目录；根因是路径选择的强推断，任务结束的清理已移走文件，尚无评分瞬间的直接路径快照。

从 MTest 仓库目录重跑一个任务：

```sh
../work/android-world-venv/bin/python scripts/androidworld-smoke.py \
  --android-world-root ../work/android-world \
  --mtest-home artifacts/androidworld-mtest-home-new \
  --serial emulator-5554 \
  --task ClockStopWatchRunning \
  --output artifacts/androidworld-clock-rerun.json
```

AndroidWorld 官方依赖里 `matplotlib==3.6.1` 没有适用于 Python 3.12 的 wheel；隔离环境使用 `matplotlib>=3.8,<4`（当前安装 3.11.2），其余依赖按该 checkout 的 requirements 安装。为完成应用初装，本地 AndroidWorld 测试副本还调整了三个 `monkey` 启动调用；没有改评分逻辑。应用安装脚本最终结束，但 Chrome、Contacts、Simple Gallery、Simple SMS 和 VLC 的首次引导报告了未自动完成，不能视为这些 App 全部已准备好。因此这里是可复核的本地适配试验，尚不是与上游默认环境严格一致的公开榜单结果。

脚本当前接受 AndroidWorld 中**单 App**任务，项目包名取官方应用映射。非 Clock 任务只设“目标 App 保持前台”这一诊断冻结检查，最终结论仍必须看官方评分。Markor 已证明这种检查会产生错误自评。多 App/系统跳转、完整应用初始化与全套任务、重复随机参数、多设备一致性、失败重试成本尚未完成。当前性能也不达标：Contacts 用 186 秒，Markor 用 399 秒，而且记录的模型输入大量重复缓存上下文。后续正式对标应固定任务集、参数种子、每任务动作及时间预算、设备镜像和初始化，报告每任务奖励分布、失败类型及置信区间，再与同条件的 Artemis 比较。
