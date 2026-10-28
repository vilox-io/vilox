# iOS 执行器构建复用：完整产物身份

## 实际问题

同一原 iOS 模拟器的受控试验中，显式指定新 xctestrun 后，准备接口返回了原准备记录和原构建路径。两个 xctestrun 的字节相同，但它们引用的 XCTest 可执行文件不同，因此该返回不能算换包成功。原始接口结果和判断保存在 `.checks/execution-reliability-20261027/ax-projection-r7-experiment/simulator-only-candidate-prepare-reused-baseline.json`、`candidate-swap-reused-baseline.json`。随后通过既有正式接口关闭本轮空闲准备，再指定候选构建，实际安装文件与候选一致，才开始试验。

原因在准备复用准入：Authority 原先只比较 artifact 文件。APK/HAP 包含实际程序，xctestrun 则描述并引用旁边的 Runner、XCTest 和 App；单独比较描述文件不能判断执行器构建相同。这是通用构建身份问题，与 Demo 控件、用例、型号或视觉模型无关。

## 所属层与实现

PreparationAdapter 负责其平台的产物匹配，Authority 消费匹配结果决定能否复用。PlatformProvider 保持现有单文件包和 testArtifact 身份逻辑。iOS 在显式指定构建时，使用准备计划和快照已经共用的 TestProductPlan，对照原已存产物集合；新增、删除、修改的引用文件均不能复用旧构建。路径以构建根目录为相对基准，同一产物移动到另一个目录仍可匹配。没有显式新构建时继续复用健康运行源，不重读构建目录。

此检查只在准备请求执行，不加入找控件、属性读取或输入热路径。没有增加第二种构建格式、兼容路径、跨动作缓存或安装重试。预检读取不到引用文件时返回原错误，不把不可检查的构建冒充旧执行器。活动输入、设备占用和未结束的旧执行源继续由原生命周期规则处理。

## 验证边界

新增测试覆盖相同描述文件下可执行文件变化、资源增删、等价目录迁移、缺失引用产物、不同描述文件下缺失产物、未指定构建时不读产物，以及 Authority 对平台非匹配和原始错误的处理。它们是源代码检查，不能替代已安装产品的正式换包验证。

本轮 Go 全仓 vet、准备／产物相关 race 测试、协议生成及 iOS 会话／原生身份／取消读取检查均已通过，主线程已复核接口、全部实现者及准备和关闭的调用顺序。具体收据位于 `.checks/execution-reliability-20261027/ios-preparation-product-identity-r9/`；这不等于后续完整候选检查或设备换包验收。共享 Engine 仍是 R6，未部署该整改；iOS 模拟器 A/B/A 试验通过原有关闭再准备的显式过程完成，不能冒称已经运行了这个修复。用户已保留 iPhone 与 Android 真机，本轮不操作它们，也不为部署而重启共享 Engine。
