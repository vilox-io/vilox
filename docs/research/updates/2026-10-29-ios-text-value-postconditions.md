# iOS 文本输入：焦点准入与最终值证明

## 本轮真实失败

iPhone 12 的基础回归 `run_14473f3f7b03efec137810b746e32cb6` 中，用例“输入保留占位文本同值、完整长值和追加语义”在 661 字符替换输入后返回 `NATIVE_READBACK_FAILED`。两个原生编辑步骤均已有成功回调，结果是 `settled_error`，不是结果未知。占位文本两项已通过，长值、追加、清空三项未执行；其余用例继续完成。原记录没有重写或补发。

原始 Runner 日志记录了相同目标、相同几何、两份相等且未截断的 661 字符完整值，同时焦点依次为 `1,0,0,0`。旧代码先比较这些焦点事实，失败后没有执行最终值与请求值的逐字比较。因此不能把它说成已经证明输入内容错误，也不能仅凭长度相等说全文已经正确。实际失焦与 XCTest 不同快照通道的焦点投影差异尚未区分。

原始材料位于 `.checks/continuation-2236c40-20261028/phone-window-iphone-round1-readback-failure-runner-context.json`，包含原日志路径及 4612–4645 行；对应输入为 `native_child_5094a554bda97a97d0900df51694d232b790938ac307f98e0de0ca8030627887`。

## 调整的职责

- 每次发送键盘事件前，继续通过当前绑定的原生目标检查身份、启用和焦点；没有删除准入检查或自动重复输入。
- 值读取只证明同一 AX 身份、类型和标识的完整原文。编辑后失焦、禁用、选中状态变化或重新布局，不单独否定已经确认的值，也不授权沿用旧坐标点击。
- 追加前的原文仍须跨读取两侧一致。输入后的确认从最新一侧取得完整值，保留逐字比较；不能重新引入字符传播过程中要求早晚原文相同的问题。
- 截断投影仍须取得同一原生编辑框的非截断原文；不把前缀或长度当作全文。普通字段相同长度的错字、缺少尾字符、换成另一个 AX 对象均应失败。
- 密码框通常只暴露掩码，不能宣称密码原文相等。其可观察条件为清空后的确为空、非空输入后的确非空；隐藏或不可读的值不证明清空成功。业务是否接受密码仍由实际登录结果验证。

上述值读取复用已有 `ViloxCanonicalReadValue`，没有增加第二套输入通道、兼容分支、冷却时间或读取重试。截图与点击锚点的组合采集继续保留原状态一致性要求。

## 焦点修正首次检查时的运行边界

生产函数检查 491 项通过，覆盖本次焦点变化及上述反例；同一套新检查对提交 `2236c405…` 的原 `NativeEvents.m` 会在焦点变化反例失败。身份、层级、值投影、组合采集、原生清空构造和几何相关检查也通过。这里执行的是 Foundation 层的生产函数与受控 SDK 边界，未加载 XCTest、未操作手机。

上述首次检查时三台手机仍使用已安装 r21，期间没有换执行器或重启 Engine。当时尚未构建、安装或获得本次源码修正的真机回归通过；后续换包结果分别记录如下，r21 的通过不能替代它。

## 换包后发现的 secure nullable 语义

源码快照 `937d258d…` 已实际换装，iPhone 与原 iOS 模拟器的完整长值/基础/Hybrid 首次回归通过。iPhone 的三条点击探针也通过；复杂业务中 9 次密码框操作均在清空已完成后回读失败，后续密码文本尚未提交。业务网络还不能计通过。

此次把后置检查改为调用 `ViloxCanonicalReadValue`，同时带入了该函数原有的 secure-null 拒绝路径。`ViloxSnapshotFacts` 将成功 nullable getter 返回的 nil 明确冻结为 `NSNull`；getter 缺失、抛错或事实缺 key 是另一种情况。此前 `secureHidden` 负例只模拟了正常 getter 返回 nil，并没有模拟读取失败，这个负例的命名和预期不成立。

当前在 canonical 归一层统一普通/secure 的成功 nullable 值；继续拒绝缺事实、异常、非字符串值、未解决截断或目标身份不一致。普通字段仍要求完整预期值相等；secure 只提供 AX 空/非空状态，业务正确性由独立登录/后端断言确认，不声称证明任意 App 内部密码存储。未增加清空特例、重试或放宽业务断言。

502 项生产函数检查通过，包含成功 nil+期望空、nil 不能确认非空、缺 value fact、非字符串以及原长值/焦点反例。同一新反例对原安装源码失败。原始失败没有保存 getter 实际类型，不能确认它一定返回 nil；实际验证结果见下一节。

本机 Apple SDK `XCUIElementAttributes.h` 把 value 定义为 nullable 的原始 Accessibility 属性。[固定 WDA 清空实现](https://github.com/appium/WebDriverAgent/blob/3d6a4e03cdd673e540289c610f7e189f8ffea434/WebDriverAgentLib/Categories/XCUIElement%2BFBTyping.m#L149-L176) 同样把成功返回 nil 的值作为无内容；其展示值另会使用 placeholder，不能拿展示值证明原始内容为空。这里只采用 getter/事实边界，不采用清空重试或 placeholder 相等捷径。

## 当前候选的构建与设备实测

最终源码快照 `c9778ca1…` 已构建、签名并实际安装对应 Engine、Studio 和 iOS 执行器，原生源码身份为 `5919bcd8…`。主线程逐文件核对真机及模拟器六份 IPA 和运行时；构建后只修改测试断言与文档，没有改安装包内的产品逻辑。

原 iOS 27 模拟器的新执行器已分别通过复杂业务 190、长值 5、基础 49、复杂 Hybrid 38、三条交互探针 15、原始 home/search 20 项检查，各 Run 的 index 均为 0、失败重试为 0、原生输入正常结算、证据可用且资源关闭。主线程重新从 Engine 读取报告，并独立取得原生 `native-read`，逐字核对 15／661／673／0 字符完整值。业务组包含真实密码清空、输入、登录、流量、Mock 和后端状态，证明该安装候选在这个模拟器上的闭环。

六组是分开的 Run，长值还在基础组内重复覆盖，不能把总检查数当成不同用例数。换网导致的原 home/search 17 项通过、3 项未执行仍保留；环境修正后新 Run 20/20 不覆盖旧记录。

原 iPhone 12 也已安装同源新 Demo 并接入新执行器。首轮被 Apple Security 拒绝启动的原始中断保留；用户完成设备端验证后，新来源、新 Run 分别完成复杂业务 190、home/search 20、独立长值 5、基础 49、Hybrid 38 和探针 15 项，共 317 项检查，30 次适用用例执行均 index=0、retry=0。主线程直接重新读取 Engine 报告：273 次 native RPC 全部完成、14 次 DOM 输入有对应凭证、全部证据可用及 Run/attempt 资源关闭。

长值原生回读逐字匹配 15/661/673/0 字符；独立从未修改的 `demo.vilox.ts` 公式重构也一致。业务与原始 home/search 中 14 次密码填充均有当前会话的完成回执，实际 POST 密码正文匹配原作者源码，登录、Mock 和独立后端状态验证通过。没有把成功的 secure 输入推导成已经取得失败当时的 AX getter 原始类型；原失败缺少该字段的限制继续保留。

独立核对入口为 `.checks/continuation-2236c40-20261028/navigation-final-sim-parent-completed-groups-audit.json`、`navigation-final-iphone-parent-completed-groups-audit.json`、`navigation-final-iphone-business-parent-raw-network-audit.json`、`navigation-nullable-parent-package-review.json`。原拒绝启动的日志在 `phone-window-iphone-navigation-final-trusted-interruption-runner-stdout-snapshot.txt`；完整结果及收尾另在[现行落实清单（旧入口已撤销）](../../IMPLEMENTATION-MATRIX.md)更新。

## 前次上游对照

2026-10-29 再次核对 Appium WebDriverAgent 的远程 HEAD 仍为 `3d6a4e03cdd673e540289c610f7e189f8ffea434`。其[输入实现](https://github.com/appium/WebDriverAgent/blob/3d6a4e03cdd673e540289c610f7e189f8ffea434/WebDriverAgentLib/Categories/XCUIElement%2BFBTyping.m#L55-L133) 在输入前处理焦点，普通输入返回事件合成结果，没有 Vilox 的全字段后置稳定比较。Vilox 保留实际最终值证明；没有照搬上游清空重试或三击兜底。只对照已读实现，不宣称上游已在同一手机运行或做过性能对比。
