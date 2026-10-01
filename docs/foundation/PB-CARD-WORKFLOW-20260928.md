# PB 卡片身份与工作台创建规则验收

当前 Codex GPT 直接实现和审查。main / 714da0703fffb76b58dea3bf2af9c0d5b791d8ea，保留已有工作树改动；没有 Pi、原生子代理、真机操作、提交或部署。

## 已完成的行为

1. PB 抓包的“保存为规则”打开独立编辑表单，可选择请求条件（如 aid）、查询条件、整包替换或字段补丁。字段补丁默认要求请求身份；所有值由服务端对照原始抓包核验，拒绝伪造条件。
2. 数组修改可以选择卡片身份字段。只为变更的卡片生成带身份的叶子字段补丁；复用已有补丁文档编辑时保留身份。上游列表重排后仍定位目标卡片，未命中的请求保持原文。
3. 不凭字段名猜测身份；身份重复、改变身份、编辑器重排/增删整个动态列表及当前不支持的嵌套身份会明确拒绝。用户可明确选择整包替换，但界面说明其不会保留未包含的未知 PB 字段。
4. 相同描述符重复加载不再更换 Registry，也不错误拦截已有请求；真正换协议仍须满足没有在途请求及旧 PB 规则已停用。

## 实际验收

- 最终20项相关测试通过：`work/vela-enterprise-goal/pb-card-contract-tests.log`。覆盖明确身份、重复/错误身份、结构修改拒绝、叶子补丁、固定版本和激活状态等。首次新增断言只因错误文本不同失败，修正为实际拒绝语义后通过。
- Go网络套件非缓存运行通过：`work/vela-enterprise-goal/pb-card-go-tests.log`，包括同描述符复用且 Registry 对象不变、不同描述符仍拒绝。
- `work/vela-enterprise-goal/desktop-capture/run-1790650679076-68558/report.json`：真实工作台、Service、Go代理、Android API33模拟器 HTTP PB 全链路。七阶段通过；前六阶段原JSON流程继续通过，新增流程真实点击选择 aid 和 cards/id，编辑 Monaco 后保存、激活，独立二进制解析验证上游从42/11重排成11/42后只改42。顶层和卡片内部未知字段、大整数及网关字段保留；aid43响应逐字节等于上游。代理与reverse恢复，无页面异常，无清理错误，唯一预期HTTP400为专门测试的在途请求拒绝。
- `work/vela-enterprise-goal/lab-pb/run-1790650596396-67007/report.json`：同一最终字段算法下，模拟器隔离客户端七项检查通过，另覆盖TLS证书校验/H2整包返回、已有补丁二次编辑、实际PB卡片重排、伪造请求条件拒绝。客户端、临时CA和reverse已清理。
- `pb-capture-form.png` 已人工检查，可见请求条件、卡片身份和独立JSON编辑器。没有重新安装桌面应用；实际前端验证不等于安装包验收。
- TypeScript/网页检查及构建、Go worker构建、脚本语法、最终差异空白检查通过。最终源码散列 `work/vela-enterprise-goal/pb-card-final-hashes.json`。

首轮联调真实暴露相同schema加载的在途请求误拒绝：`desktop-capture/run-1790650305776-60882/report.json`，原失败保留，清理成功。修复后完整重跑通过。

## 上游参考

实际阅读 jsondiffpatch 的官方 [数组文档](https://github.com/benjamine/jsondiffpatch/blob/master/docs/arrays.md) 与 [arrays.ts](https://raw.githubusercontent.com/benjamine/jsondiffpatch/master/packages/jsondiffpatch/src/filters/arrays.ts)。matchItems 在有 objectHash 时按身份比较，无对象身份时可按位置；LCS用于移动识别。本实现借鉴明确对象身份的条件，并继续使用 PB message 上的字段补丁，而非将 JSON 数组整体重编码。没有复制位置回退；没有增加运行时依赖。不把当前动态master访问称为固定提交或整仓审计。

## 剩余门槛

- 本次桌面到模拟器的完整链路是HTTP承载的PB；TLS/H2在独立模拟器客户端链路验证，尚未合并为完整桌面HTTPS/PB链路。没有Bilibili真实广告业务、全局证书信任、pinning或QUIC验收。
- 当前单层动态列表编辑通过；列表插入/删除、嵌套多层动态身份、已有文档增加另一张未绑定卡片的编辑与身份配置仍须完善，不能用整体替换掩盖。
- 完整底座各平台持续回归、自动用例/变体生成、自主执行与独立验收、Electron交付及总清单其他事项仍未全部完成。目标保持 active。
