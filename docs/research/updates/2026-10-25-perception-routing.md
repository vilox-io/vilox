# OCR与视觉模型：用途路由和后端选择

2026-10-25。主线程只读调研与设计；没有安装/执行上游模型，没有调用付费推理，没有复现准确率或性能榜单。

结论落在[界面感知设计](../../SCREEN-PERCEPTION-DESIGN.md)。移除Apple Vision硬绑定不等于取消文字识别这一产品能力；结构化读取、文字提取、目标定位、外观判断需要各自合同，按任务调用，共用现有Engine、GoalRunner与输入所有者。

| 来源 | 本轮实际检查 | 采用判断 |
| --- | --- | --- |
| RapidAI/RapidOCR | 远程HEAD `cee004f994a32f6cbb860e8d3de846a729ecec64`；取回该提交README，核官方安装/推理引擎说明 | 可先试CPU/ONNX部署路线；推理引擎和语言模型是明确依赖。不据README承诺手机中文准确率或启动延迟 |
| PaddlePaddle/PaddleOCR | 远程HEAD `dab3fe35379033fdcb2d0e9572fac0b36c9a9ebf`；取回该提交通用OCR管线说明，另读官方VL文档 | 通用文字识别与复杂文档解析应分别评估；不默认把文档解析流水线带进移动UI底座 |
| Midscene | 读取当前官方API文档中的定位、查询和断言分类；本轮未重新审计其全仓源码 | 吸收任务能力拆分的思路，避免用一个“视觉”方法同时承担点目标、读原文和判通过；不嵌入其运行器 |
| Vilox当前源码 | model/configuration、orchestrator目标循环/视觉定位/图像基线/agentQuery | 当前视觉定位和固定基线可保留；agentQuery仍取combined并用generate用途，尚未达到完整的感知路由设计 |

版本/取回范围见[来源登记](2026-10-25-perception-routing.sources.json)。公开项目总表登记两个新候选，状态仅为文档核对、未选型。旧iCTRL、MobileRun、MobileNext、Maestro、Airtest等固定版本比较继续作为历史来源，不以旧克隆冒充本次最新源码。

主线程选择：普通结构化测试不触发OCR/VLM；图标、自绘目标按需视觉定位；需要精确原文时走专门文字提取；外观语义和固定图像比较分开。新OCR仅在同一套移动截图的文字/数字错误、定位错误、误通过、冷/热延迟及1/3/5并发资源验证后选择。现在没有“已胜出”的新后端。

官方来源：[RapidOCR](https://github.com/RapidAI/RapidOCR)、[RapidOCR安装说明](https://rapidai.github.io/RapidOCRDocs/main/en/install_usage/rapidocr/install/)、[PaddleOCR通用管线](https://github.com/PaddlePaddle/PaddleOCR/blob/main/docs/version3.x/pipeline_usage/OCR.en.md)、[PaddleOCR文档视觉管线](https://github.com/PaddlePaddle/PaddleOCR/blob/main/docs/version3.x/pipeline_usage/PaddleOCR-VL.en.md)、[Midscene API](https://midscenejs.com/reference/)。


## 后续实现和本地复测

已以可选`rapidocr-api`协议接入真实RapidOCR API multipart服务，非内置Apple OCR替换壳。
隔离环境使用rapidocr_api0.2.0、rapidocr3.10.0及onnxruntime1.31.0。
三张独有标记的中英文、小字、深浅主题合成图在1/3/5并发命中该组全部预设字段，
包括9007199254740993。默认small模型实测CPU峰值867%、RSS1.50GB；
同一模型ORT intra2/inter1时568%、RSS1.48GB，但延迟增加。
因此不采用为默认常驻依赖，只提供真实可用的可选连接。
Go adapter亦对实际服务完成原图请求及读回；协议受控测试不冒充真实VLM测试。
详细数据与边界见[界面感知设计](../../SCREEN-PERCEPTION-DESIGN.md)。

这些结果没有证明OCR手机UI准确率、优于VLM或五台原生设备验收。
Decision／Jev协议与图像输入单独验证，不因该文字服务接入而合并为生成调用。
