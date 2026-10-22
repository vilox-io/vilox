# 用户历史项目引用补录

扫描完成：`2026-10-22T06:06:10.232378+00:00`。不是只翻最近消息；本轮检查本机 `sessions` 和 `archived_sessions` 中 **6096 份 rollout 文件**，排除 5829 份子代理记录后，扫描 267 份主会话文件、254 个会话 ID，检查 22877 条用户消息记录，并读取其引用的 78 份粘贴文本附件，缺失附件 0，读取错误 0。重复 message/event 和重放引用按会话、消息哈希与项目去重。

从这些用户消息中找回 **49 个精确公开 GitHub 仓库地址**，均已列入 [总登记](UPSTREAM-TRACKING.json)。其中 **15 个不在此前 97 条引用中**；包括客户端／UI、构建和其他工具会话，不擅自删掉，也不全算作 Vilox 底座候选。另合并既有清单及后续实际选读的项目，避免只保留用户最初点名的几个。

## 覆盖限制

扫描的是本机可访问的 Codex 主会话和归档的用户角色文本，采用链接／项目名提取，再核对去重结果；没有人工逐条重读所有无关对话。用户转贴的引用和自动化消息可能也出现在用户角色记录中，因此「出现过」不代表用户推荐或授权复制。没有复制完整对话、凭据、公司业务代码或私有仓库地址。

用户已明确这些讨论均在本机 Codex 进行，因此云端不属于本次待补范围。本轮已覆盖上述本机可访问记录与粘贴文本；已永久删除的记录和只在图片中的链接无法由文本扫描保证收齐。

## 精确链接清单

原始会话、时间和消息 SHA256 均记录在 JSON 的 `userMessageReferences`。下面按项目显示最早一条引用；时间为 UTC。

| 项目 | 首条可访问引用时间 | 来源会话 ID |
| --- | --- | --- |
| [0xNatoshi/jev-codex-router](https://github.com/0xNatoshi/jev-codex-router) | 2026-09-21T16:46:16.471Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [appium/appium-ios](https://github.com/appium/appium-ios) | 2026-10-07T09:56:28.012Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [appium/appium-remote-debugger](https://github.com/appium/appium-remote-debugger) | 2026-10-07T09:56:28.012Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [bazelbuild/apple_support](https://github.com/bazelbuild/apple_support) | 2026-07-03T18:28:28.211Z | `019f0299-ce88-7471-ac1e-c4d3a4483021` |
| [bazelbuild/buildtools](https://github.com/bazelbuild/buildtools) | 2026-07-04T12:18:48.449Z | `019ec938-8b5c-7273-a90d-5d08903f6786` |
| [bluechips-zhao/DITING](https://github.com/bluechips-zhao/DITING) | 2026-10-19T17:18:08.810Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [chrisbanes/haze](https://github.com/chrisbanes/haze) | 2026-04-01T18:36:38.737Z | `019d2f73-d786-7780-abac-b54985b138a7` |
| [devagrawal09/jev-review](https://github.com/devagrawal09/jev-review) | 2026-09-21T16:33:54.534Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [Dimezis/BlurView](https://github.com/Dimezis/BlurView) | 2026-04-01T18:26:19.022Z | `019d2f73-d786-7780-abac-b54985b138a7` |
| [droidrun/droidrun](https://github.com/droidrun/droidrun) | 2026-10-03T04:43:51.341Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [droidrun/mobile-jev](https://github.com/droidrun/mobile-jev) | 2026-09-21T16:22:12.439Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [ellipsis-dev/blink](https://github.com/ellipsis-dev/blink) | 2026-09-21T16:39:07.270Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [FletchMcKee/liquid](https://github.com/FletchMcKee/liquid) | 2026-04-01T18:33:03.004Z | `019d2f73-d786-7780-abac-b54985b138a7` |
| [fscarmen/sing-box](https://github.com/fscarmen/sing-box) | 2026-05-29T07:33:41.310Z | `019db50d-eda8-7bc0-987d-31e0dc72f602` |
| [google/artemis](https://github.com/google/artemis) | 2026-09-22T15:54:07.934Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [grpc/proposal](https://github.com/grpc/proposal) | 2026-07-04T16:51:25.170Z | `019f0299-ce88-7471-ac1e-c4d3a4483021` |
| [heyjunpenn/awesome-jev](https://github.com/heyjunpenn/awesome-jev) | 2026-09-22T15:01:37.645Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [HuolalaTech/hadice](https://github.com/HuolalaTech/hadice) | 2026-09-29T10:35:42.636Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [IPADS-SAI/MobiAgent](https://github.com/IPADS-SAI/MobiAgent) | 2026-10-03T04:43:51.341Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [itsmostafa/typesafe-mcp](https://github.com/itsmostafa/typesafe-mcp) | 2026-09-21T16:41:03.644Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [jerryjliu/docjev](https://github.com/jerryjliu/docjev) | 2026-09-21T16:55:53.106Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [jkudish/jev-mcp](https://github.com/jkudish/jev-mcp) | 2026-09-21T16:41:41.975Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [kachetong1314/ninja](https://github.com/kachetong1314/ninja) | 2026-09-02T20:46:20.544Z | `019db50d-eda8-7bc0-987d-31e0dc72f602` |
| [leeguooooo/iphone-use](https://github.com/leeguooooo/iphone-use) | 2026-10-16T18:47:18.931Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [lynx-family/lynx](https://github.com/lynx-family/lynx) | 2026-06-11T17:31:48.681Z | `019eb7b2-b62c-7382-939a-fa6d79ffe37a` |
| [minitap-ai/mobile-use](https://github.com/minitap-ai/mobile-use) | 2026-10-03T04:43:51.341Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [mobile-dev-inc/maestro](https://github.com/mobile-dev-inc/maestro) | 2026-10-03T13:16:59.625Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [mobile-next/mobile-mcp](https://github.com/mobile-next/mobile-mcp) | 2026-09-25T17:04:38.841Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [mobile-next/mobilecli](https://github.com/mobile-next/mobilecli) | 2026-09-25T17:22:24.574Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [mobile-next/mobilewright](https://github.com/mobile-next/mobilewright) | 2026-09-25T17:22:24.574Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [modstart-lib/linkandroid](https://github.com/modstart-lib/linkandroid) | 2026-10-16T18:50:18.509Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [nano-muse/nanoMuse](https://github.com/nano-muse/nanoMuse) | 2026-10-16T18:47:45.106Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [OpenMinis/iCTRL](https://github.com/OpenMinis/iCTRL) | 2026-10-13T11:52:58.241Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [qkal/Canny](https://github.com/qkal/Canny) | 2026-09-21T16:44:04.007Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [QuantumNous/new-api](https://github.com/QuantumNous/new-api) | 2026-05-08T06:31:08.634Z | `019db50d-eda8-7bc0-987d-31e0dc72f602` |
| [router-for-me/CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) | 2026-06-08T04:35:44.896Z | `019db50d-eda8-7bc0-987d-31e0dc72f602` |
| [ShawnPana/phone-harness](https://github.com/ShawnPana/phone-harness) | 2026-10-14T21:06:55.992Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [sinyu1012/proxypin-mcp-workbench](https://github.com/sinyu1012/proxypin-mcp-workbench) | 2026-10-19T10:46:45.723Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [TencentQQGYLab/AppAgent](https://github.com/TencentQQGYLab/AppAgent) | 2026-10-03T04:43:51.341Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [tester-army/e2e](https://github.com/tester-army/e2e) | 2026-10-03T06:47:04.842Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [TianyuCodings/JevHarness](https://github.com/TianyuCodings/JevHarness) | 2026-09-21T16:16:45.618Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [WecomTeam/wecom-cli](https://github.com/WecomTeam/wecom-cli) | 2026-05-19T07:17:21.692Z | `019e0c86-1e59-7511-8c63-8d6b2cb84ba4` |
| [Wei-Shaw/sub2api](https://github.com/Wei-Shaw/sub2api) | 2026-05-08T06:03:37.817Z | `019db50d-eda8-7bc0-987d-31e0dc72f602` |
| [wuyoscar/jev-skill](https://github.com/wuyoscar/jev-skill) | 2026-09-21T17:22:54.307Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [X-PLUG/MobileAgent](https://github.com/X-PLUG/MobileAgent) | 2026-10-03T04:43:51.341Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [xinwang-nwpu/jev-mobile](https://github.com/xinwang-nwpu/jev-mobile) | 2026-09-23T12:59:24.924Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [yetone/magpie](https://github.com/yetone/magpie) | 2026-10-01T13:47:24.367Z | `01a0f797-2575-7520-9cf1-4f2194b84747` |
| [zhongerxin/iPhone-use](https://github.com/zhongerxin/iPhone-use) | 2026-10-08T16:17:51.929Z | `01a0c4c1-5331-7d60-ad8a-b983646ff5e8` |
| [zyycn/codex-proxy-rs](https://github.com/zyycn/codex-proxy-rs) | 2026-09-15T07:54:28.206Z | `019db50d-eda8-7bc0-987d-31e0dc72f602` |

## 仅名称、别名和内部参考

| 用户称呼 | 登记与判定 |
| --- | --- |
| MobileRun | `droidrun/mobilerun` |
| Mobile Next | `mobile-next/mobile-mcp`、`mobile-next/mobilecli`、`mobile-next/mobilewright`；涉及多仓，名称引用不能单独确定其中某个仓库 |
| agent-device | `callstack/agent-device` |
| iCTRL | `openminis/ictrl` |
| iphone-use | `leeguooooo/iphone-use`、`zhongerxin/iphone-use`；涉及多仓，名称引用不能单独确定其中某个仓库 |
| DITING | `bluechips-zhao/diting` |
| Artemis | `google/artemis` |
| 哥布林 / GoblinX | 内部参考 `goblin-x`；独立登记，不编造 GitHub 地址 |
| bmitmproxy | 内部参考 `bmitmproxy`；独立登记，不编造 GitHub 地址 |
| Hassan | 内部参考 `hassan`；独立登记，不编造 GitHub 地址 |
| 谷歌那个 | 只给出简称的消息不能单独确定项目；已保留 google/artemis 与 google-research/android_world 两个独立项目，不把它们视为同一个。 |

名字相近也不擅自合并：两个 iphone-use 仓库、两个 mobile-use 项目分别保留；只有原登记明确确认的 agent-device 迁移别名和 MobileRun 历史仓库别名合并。今后遇到新简称先记录，再用实际链接／源码确认。

## 本轮比此前 97 条引用新找回的精确地址

- [bazelbuild/apple_support](https://github.com/bazelbuild/apple_support)
- [bazelbuild/buildtools](https://github.com/bazelbuild/buildtools)
- [chrisbanes/haze](https://github.com/chrisbanes/haze)
- [Dimezis/BlurView](https://github.com/Dimezis/BlurView)
- [FletchMcKee/liquid](https://github.com/FletchMcKee/liquid)
- [fscarmen/sing-box](https://github.com/fscarmen/sing-box)
- [grpc/proposal](https://github.com/grpc/proposal)
- [kachetong1314/ninja](https://github.com/kachetong1314/ninja)
- [lynx-family/lynx](https://github.com/lynx-family/lynx)
- [QuantumNous/new-api](https://github.com/QuantumNous/new-api)
- [router-for-me/CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI)
- [WecomTeam/wecom-cli](https://github.com/WecomTeam/wecom-cli)
- [Wei-Shaw/sub2api](https://github.com/Wei-Shaw/sub2api)
- [yetone/magpie](https://github.com/yetone/magpie)
- [zyycn/codex-proxy-rs](https://github.com/zyycn/codex-proxy-rs)
