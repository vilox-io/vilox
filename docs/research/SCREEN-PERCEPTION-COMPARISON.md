# 界面感知与 OCR：来源复核

历史快照说明：本文的“当前实现”指当时复核的版本。2026-10-25已移除Apple Vision OCR专用链路；当前设计及待选后端以[界面感知设计](../SCREEN-PERCEPTION-DESIGN.md)和[本轮补充](updates/2026-10-25-perception-routing.md)为准，下面的固定上游源码与失败记录不改写为当前能力证明。

本次复核回答 Apple Vision 的来源及其他上游的实际路线。下表只代表列出的固定版本及所读调用链，不宣称项目的全部能力，也不把不同项目的耗时描述当成 Vilox 的性能测试。

## Vilox 现有选择的来源

重构前提交 `2be06b4148bee83505708c81a119fe70f88c472e` 的 `host-ocr/main.swift` 已经 `import Vision`，创建 `VNRecognizeTextRequest`，消费明确的语言、revision、recognitionLevel 和截图，返回文字框。该路径的 Git 历史包含更早的 `c8da78a`。因此 Apple Vision 不是本次 Go 重写首次引入的方案。

当前实现是 `engine/internal/screentext/vision_darwin.m`：Mac 运行 Vision，处理设备已捕获的截图；`screentext.go` 和 `orchestrator/screentext.go` 负责配置、图像身份及证据范围。重构沿用了既有技术选择。现有记录不能证明它是下列候选在同一语料、相同机器和相同质量要求下比较后的优胜方案。

## 固定版本的实际机制

| 项目与源码 | 所读路径的机制 | 对 Vilox 的含义 |
| --- | --- | --- |
| [iCTRL / RPCMethod.swift](https://github.com/OpenMinis/iCTRL/blob/d88bbf0b3a5addead31b4298d605d7ac7a87d6e7/iCTRLKit/RPCMethod.swift#L45-L67)、[ActionHandler.swift](https://github.com/OpenMinis/iCTRL/blob/d88bbf0b3a5addead31b4298d605d7ac7a87d6e7/iCTRLUITests/ActionHandler.swift#L7131-L7255) | XCTest 元素与 ref 优先；树缺少可见内容时，iPhone 上的 Vision 识别截图，返回文字框及坐标。明确指出 OCR 没有元素身份，图标不可见，滚动后坐标过期。 | 支持“结构化定位与截图 OCR 分工”，不能证明 Mac Vision 的当前运行稳定性。它的执行位置与 Vilox 不同。 |
| [MobileRun Portal / AccessibilityTreeBuilder.kt](https://github.com/droidrun/mobilerun-portal/blob/cc3fa91b15847ca9f7cc9a5afdd6b8e1db7e4ec2/app/src/main/java/com/mobilerun/portal/core/AccessibilityTreeBuilder.kt#L19-L62)、[MobileRun / fast_agent.py](https://github.com/droidrun/mobilerun/blob/301856138c6edeb2ae692bfab85b279ace520e59/mobilerun/agent/fast_agent/fast_agent.py#L294-L407)、[screenshot_provider.py](https://github.com/droidrun/mobilerun/blob/301856138c6edeb2ae692bfab85b279ace520e59/mobilerun/tools/ui/screenshot_provider.py#L25-L100) | Portal 提供无障碍结构；Agent 可附带截图给模型，另有明确的 screenshot-only 模式及坐标变换。 | 多模态模型可以直接理解图像，不要求先用本地 OCR 将截图转成文字。截图尺寸和输入坐标必须明确。 |
| [MobileNext mobile-mcp / server.ts](https://github.com/mobile-next/mobile-mcp/blob/cd3cb571cb0d2248bb5fa925122bfdb7c82119c9/src/server.ts#L85-L104)、[webdriver-agent.ts](https://github.com/mobile-next/mobile-mcp/blob/cd3cb571cb0d2248bb5fa925122bfdb7c82119c9/src/webdriver-agent.ts#L274-L299) | 显式设备 ID；优先列元素及 ref；iOS 从 WDA source 取树，截图独立提供，用于树中缺失的目标或外观判断。 | 普通界面操作不应强制依赖 OCR。该项目属于 MobileNext，不应重复算成两个独立技术方案。 |
| [Mobilewright / locator.ts](https://github.com/mobile-next/mobilewright/blob/9f5db7b0a9a84b505b493d96c1d7d84fd0da1d3d/packages/mobilewright-core/src/locator.ts#L60-L150) | getByTestId/getByText/getByRole 等构造定位条件，从当前 view hierarchy 解析目标。 | 可维护的回归代码需要语义 Locator；不能把长期复用的测试退化成历史坐标脚本。 |
| [Maestro / IOSDriver.kt](https://github.com/mobile-dev-inc/maestro/blob/028c18b9ce7441c117f161da4dfe8007e46fa61d/maestro-client/src/main/java/maestro/drivers/IOSDriver.kt#L191-L210)、[AndroidDriver.kt](https://github.com/mobile-dev-inc/maestro/blob/028c18b9ce7441c117f161da4dfe8007e46fa61d/maestro-client/src/main/java/maestro/drivers/AndroidDriver.kt#L327-L343) | iOS 读取 AX hierarchy；Android 解析原生 hierarchy 并可增强 WebView。 | 原生结构、Web 文档和截图具有不同事实来源；普通 selector 无需由 OCR 推断。这里只判断 contentDescriptor 调用链，不宣称 Maestro 完全没有其他视觉能力。 |
| [Midscene / README.zh.md](https://github.com/web-infra-dev/midscene/blob/b0dcc8dae938ce59b4e89593bda6d5ad1457548b/README.zh.md#L52-L88)、[模型配置](https://github.com/web-infra-dev/midscene/blob/b0dcc8dae938ce59b4e89593bda6d5ad1457548b/packages/shared/src/env/types.ts#L480-L495) | 以截图和视觉语言模型定位、理解及断言，覆盖纯图标、自绘内容等。 | 图像语义理解不同于 OCR；“有 OCR”不能替代 Agent 的视觉定位及断言。模型使用仍有调用成本和延迟，不能推定比本地识字更快。 |
| [Airtest / cv.py](https://github.com/AirtestProject/Airtest/blob/d729c631d2032521be1e2168a249a2a89d79af2a/airtest/core/cv.py#L153-L199) | 模板图片、缩放和图像特征匹配，返回匹配位置。 | 这是图像定位路线，不等同于文字识别或需求理解；素材、主题、分辨率变化需要单独评估。未因此给 Vilox 新增模板匹配实现。 |
| [droidsight / vision.rs](https://github.com/edgecasehuman/droidsight/blob/acc44d942b4d679d8e5c49ea439b5c8c06868e99/src/vision.rs#L831-L858)、[Argent / screenshot-diff-ocr.ts](https://github.com/software-mansion/argent/blob/f0e04a63e7f292e5f8b739430b05900406691b37/packages/tool-server/src/tools/screenshot-diff/screenshot-diff-ocr.ts#L75-L108) | 主机调用 Tesseract；droidsight 可输出文本/TSV 框，Argent 此路径使用英语稀疏文字 OCR 来辅助截图差异。 | 可作为不依赖 Apple 框架的候选，但要维护程序与语言数据；不能从英语差异辅助路径推出中文移动界面准确率。 |
| [hmnextauto / _ocr.py](https://github.com/ziguiway/hmnextauto/blob/18f2cd59c4c8ea561c49f2c9f7e99f4cd58cc7e2/hmnextauto/_ocr.py#L81-L132) | Python 可选 EasyOCR，惰性加载 Reader、语言与模型目录，可指定 GPU。 | 鸿蒙截图文字识别也可在电脑完成；增加 Python、模型分发和计算资源成本，应与已有分发要求一起评估。 |

DITING 的任务规划、执行、预算、复测和证据关系属于另一个层次。[项目说明](https://github.com/bluechips-zhao/DITING#readme)定位是自主渗透测试工作台，不能把它的 Planner/Worker 当成移动界面 OCR 引擎的选型依据。本次没有重审其全部源码或提出新的整合方案。

## 当前产品边界与未决项

1. 原生控件由原生树定位，WebView 由真实文档定位。明确的文字、状态和网络/业务断言不应要求先运行 OCR。
2. 视觉 Agent 读取真实截图，通过配置的视觉模型理解外观、图标或自绘目标。它与截图文字读取是独立入口，不把模型描述当成原生属性。
3. Screen OCR 是显式的截图文字能力。Apple Vision 是当前 macOS 实现，不是智能测试的定义，也不是其他能力的前置条件。OCR 文字框不等于带身份、类型、可编辑性及可操作性的原生元素。
4. 本轮 macOS 的 accurate/revision 3 在独立官方 API 调用中仍报 E5RT 错误；fast/revision 3 和 accurate/revision 2 的探针结果不同。使用同一张 PNG、同一配置，编译执行未经修改的重构前 `host-ocr/main.swift`，也实际返回 `RECOGNITION_FAILED`。这证明观察到的故障并非 Go 实现独有，不能据此认定系统框架就是根因。根因未确定，不能用自动切换模式、降质量或修改测试预期掩盖。诊断记录：`.checks/verification/native-repair-20261020/vision-r19-independent-diagnostic.json`、`vision-original-comparison/result.json`。
5. 尚无同一套中英文、深浅主题、小字、自绘、滚动场景上，Vision/Tesseract/EasyOCR 等的质量、冷/热延迟和资源横评。因此维持明确的当前实现及失败状态，不声称已证明最优，也不为这次问答直接更换后端。
