# Android 原生菜单冷启动与启动就绪验收（2026-09-30）

当前 Codex 直接实现并复核。工作区 main@714da0703fffb76b58dea3bf2af9c0d5b791d8ea，已有工作保留；没有 Pi、新代理、Git 交付、部署、物理设备、信任库修改或 Applications 替换。全部运行证据在仓库旁 work/vela-enterprise-goal/native-menu/。Demo 是独立底层夹具，不证明 Bilibili 广告业务通过；完整目标仍未完成。

## 复现与来源

原 helper revision19 的50轮冷启动中有4次派发前拒绝（run-1790754931802）。按钮 rawBounds 曾为 [124,1120,1124,1246]，后续刷新为 [40,1094,1040,1220]；整个窗口发生变换。未发送不安全点击，未重放失败动作。

只增加根节点诊断的 revision20 仍失败3/50（run-1790755187213）；根节点一致性与不一致后子树失效的 revision21 仍失败6/50（run-1790755494079）。其中4次目标拒绝、2次启动/等待超时。pmset 实际记录同时间的合盖休眠173秒及维护休眠96秒，见 revision21-host-suspend.txt 与 revision21-failure-audit.json。长暂停不能归因于助手几毫秒的读取，也不能作为通过。

新增显式清缓存对照仍失败2/30（run-1790762463797）。完整 HYBRID 批次单独改动 revision22 失败25/50（run-1790762761259）：根已更新而按钮仍持有上一帧缩放坐标。revision22加显式清缓存对照失败1/30（run-1790762887414），目标在最后检查时发生整体移动。

实际模拟器为 AndroidWorldAvd/emulator-5560，Android13/API33；不是编译 SDK35。已读本机 Android33 的 AccessibilityInteractionClient、AccessibilityInteractionController、AccessibilityNodeInfo、AccessibilityCache 与 AccessibilityService。refresh() 绕过缓存但不写回；中断式预取可以用当前批次节点满足随后到达的查询，匹配不比较新的窗口矩阵。完整批次与刷新缓存是两个不同问题。Android33和35对一般 TYPE_WINDOWS_CHANGED 会清全部缓存，仅 accessibility-focused 单项变化只清窗口缓存；早先“窗口边界变化只清窗口缓存”的解释不成立。

固定 ARTEMIS 上游371aa6df56880643da57b30da936e9812fb0ec66与原文件继续保留，没有复制整个服务或改用第二执行后端。

## 最终合同

helper revision24 在API33+采集前，对已知活动根调用 clearCachedSubtree；HYBRID加FLAG_PREFETCH_UNINTERRUPTIBLE，以一个有上限的批次返回节点。根、子节点和活动窗口备用发现路径使用相同预取选项；校验根及动作目标的根/后代路径不启动异步预取（API33+的getRoot(0)/getChild(index,0)）；最后目标仍refresh并核对身份和rawBounds。下面API33继续使用既有框架缓存，未新增平台验收。Android缓存内部可能因拓扑缺失扩大失效范围，不声称框架一定只删除该子树。

根的遍历前、序列化和遍历后 rawBounds 必须相等；不一致返回 READ_MOVING，保留诊断。Host对revision21+要求整数版本、整数正面积矩形、三组几何相等且匹配真正活动根的 rawBounds。损坏或矛盾数据不能开启动作，也不会被重试成正常快照。旧的受支持整数revision继续兼容。没有放宽现有1500ms采集合同、唯一目标、身份、可见性、rawBounds或动作结果规则；已有一次空闲后读取重试保留，动作不会自动重试。

revision23单独通过50/50（run-1790763233579），但独立100轮仍有3次真实目标移动拒绝（run-1790763332611）。因此没有仅凭首轮通过宣称冷启动修复。

原生窗口独立采样 window-1790763565712 证实 am start -W 返回后，目标窗口仍处于 starting_reveal，随后启动页 window_animation/mAnimatingExit 持续；采样0–5仍在变化，6–14就绪。新 android-launch.ts 解析实际 WindowManager windows 段、精确包名和 focused window ID，要求目标绘制/显示及相关窗口无动画证据。缺字段或格式不支持不能证明就绪；其他包动画不会阻断目标。AndroidDriver在明确启动应用之后、首次语义取树之前应用该门槛；Runtime使用已有就绪读取循环和用户启动预算。后续正常读取不重复执行窗口检查。没有固定睡眠、动画设置修改、额外启动或点击重试。

截图专用冷启动观察仍可采集可见帧，不据此证明语义就绪或UI不存在。该检查不保证应用内部动画、后续异步布局或其他窗口永不改变；每个动作原有最后检查继续执行。OEM/其他Android版本的窗口文本格式和持续动画行为尚未验收，不能据此宣称普遍兼容。

## 验证记录

加入窗口门槛的首个100轮（run-1790763955571）有3次启动/等待失败，时间与新的合盖/维护休眠匹配；保留全轮失败，不排除后重新计算“通过率”。后续独立100轮、完整配置Node、滚动与包验收的最终结果见下面追加记录；此首轮仍失败。

两个根数据合同测试覆盖矛盾矩形、序列化根、版本兼容、无派发/无重试；三个启动合同测试覆盖启动页动画、包名前缀隔离、焦点、缺字段、未绘制窗口和门槛期间零取树/零重新启动。历史相关60项及配置Node563/563通过；后续修正和新问题对应的最终568项检查见追加记录。

## 复核与剩余范围

父级检查实际Java采集/最后目标刷新、Android33预取/缓存来源、TypeScript校验、Driver launch/observe/act、Runtime预算/就绪循环及SDK/CLI消费者。复核发现revision缺失可能绕过新增校验，已要求整数版本并补负例；最终追加检查与源码哈希已对应修正后的构建。

没有同条件运行原始ARTEMIS或宣称速度优于上游。菜单样本的读耗时只描述当前夹具；长时间稳定性、断电、其他设备/平台、完整桌面与真实Bilibili广告Mock/曝光/点击链仍不能由这些测试证明。指定模拟器用户CA授权和iOS/Harmony模拟器Bilibili应用仍未齐备，不修改外部业务状态。

## 第24版最终复核与新增失败记录

第23版历史独立100轮 run-1790776531367 为100/100；后续整数版本校验对保存的799包重验通过，并有严格校验源码20/20、SDK/CLI/MCP14项和滚动20次历史通过。上述不能代替第24版的原生APK及分发验收。父级复核发现动作目标的缓存未命中路径仍可能启动异步预取，已使用无预取根/子节点访问并升级collector24；未放宽最后目标检查。

第24版首个100轮 run-1790778578338 为93/100，66–72连续7次在ADB启动阶段失败，零观察/零helper交换；closed/routesUnchanged均true。失败时段未见主机Sleep/Wake记录，不归因于合盖。第二个独立100轮 run-1790779119350 为0/100：前两次空ADB错误，第三次启动预算耗尽，后97次由于未完成底层调用保留锁而拒绝；最终清理通过。全部原始报告和revision24-failure-audit.json保留，不排除失败后重算通过率。

发现runCommand对空Buffer stderr使用truthy判断导致丢失退出信息。只修复诊断：保留退出码、signal、killed及有界stderr，不输出命令参数、不增加重试/超时/锁绕过；新增3项实际子进程回归检查通过，相关总32项通过。初次测试导入源码超出rootDir导致构建失败，已改为既有dist导入模式并删除该次生成的未跟踪JS/maps；原失败日志及清理清单保留。验收脚本只增加失败shell阶段/预算/耗时记录，不改变命令。没有足够证据追溯此前空ADB错误的退出原因；外部编译负载也不能当作已证实因果。

带完整失败诊断的5/5（run-1790779415827）及独立100/100（run-1790779484524）通过。后一轮helper24 SHA256 e75f9a6c09f144d4cdef4b053f5c59ee78610345cd98bbfb36f5888721b055f4，798次snapshot交换（796成功、2次READ_TIMEOUT，由既有允许的只读重观测恢复，未重放动作）、347次pending/100次ready窗口读取、0次shell失败，closed/routesUnchanged=true、cleanupErrors=[]。实际时间分位数见revision24-accepted-summary.json；只描述该Demo样本，不代表上游优劣或Bilibili业务。最终13个相关源文件及Runtime/SDK/Driver合同的父级复核见reviewed24-source.json。

完整配置Node首轮565/566、零跳过，唯一失败是visual-review timeout fixture未在其500ms子进程预算内完成启动；保留日志，不修改产品预算。限制测试并发后的完整重验与最终包结果追加如下。

完整配置Node限制并发4后566/566、零失败/零跳过（24.140s）；TypeScript/网页check及git diff --check通过。首轮完整套件的565/566日志保留，最终新增诊断后的源码检查已对应本轮构建。

## 最终分发复验发现的桌面退出问题

第一次第24版Mac包8项检查、88后端JS/46设备JS/98网页/Go/helperAPK及清单对应；独立362包文件及strict类型通过。但actual packaged WebView run-1790780180680虽生成11阶段passed报告，正常关闭曾长时间挂起，最后由父级停止自有Electron网络utility才退出。因此该轮不能作为正常退出通过；以desktop24-hung-cleanup.json的accepted=false解释为准，原报告保留。

本机Node26.10.0对已接受但尚无HTTP请求的TCP连接能正常close；实际Electron44.4.5内嵌Node24.21.0却保留该连接并等待对端断开，已在同一startServer上独立复现。包内_http_server来源确认closeIdleConnections只处理框架登记的HTTP连接。新增未发送请求与不完整HTTP头两项回归在修复前Electron运行时均失败（其余4项通过），日志保留。

修复仅追踪尚未进入HTTP请求处理的连接，在既有请求drain与Service.close成功、server.close停止接受新连接后关闭这些空连接。开始请求后从集合删除，正在执行的请求、服务关闭失败及租约保留规则不变。父级复核server/service/lease/Electron退出消费者，最终相关17文件哈希见reviewed24-source.json。最终Electron合同与生命周期检查、完整Node和新包实际复验结果继续追加，不使用首轮退出人工介入报告替代。

独立消费者初次offline安装因^26.6.2解析到未缓存的@types/node26.6.3失败，已在测试消费者中固定仓库同版26.6.2并成功；未修改库依赖。字节脚本先错误地从asar取extraResources而失败，已按electron-builder合同从Resources/bin和Resources/native-assets读取；其后全部对应。此前包文件readback及消费者为此时版本；server退出修复后须重新对应新的Mac包。

桌面退出修复后Electron合同+生命周期19/19、零跳过通过。随后完整Node套件尚在运行时父级误启动npm check（会重建device），造成运行中模块缺失等错误；该轮不可作为验证结论，原日志desktop-final-overlapped-build-failed.log保留。check本身通过，完整套件在所有构建结束后以并发2重跑；不以环境原因推断全部失败均非产品问题。

所有构建结束后的最终完整配置Node（并发2）568/568、零失败/零跳过，35.792s；日志desktop-final-full568.log。最终check通过，Electron19项通过。文件/日志对mobilecli固定SHA的源码对照已记录upstream-files-logs-source-map.md，仍是缺口分析，不宣称功能或同条件性能通过。

## 最终已完成的分发与运行验收

server退出修复后的Mac包再次8项通过；全部88后端JS（包括strategies/traffic嵌套模块）、46deviceJS、98web文件以及Go/helperAPK/清单与当前源码构建逐字节对应，helpercollector24。包未签名、未部署、未替换Applications。独立fresh-consumer24重新核对全部362文件（device337/wright22/cli3），tgz SHA512/长度、安装文件、源码/生成文件均一致；strict类型检查无skipLibCheck通过。

最终actual packaged WebView run-1790782899325：11阶段通过，正常退出无需人工干预，closed/routesUnchanged=true，pageErrors/cleanupErrors为空；webview-panel.png已视觉检查。前一次挂起报告仍保留且明确不算正常退出通过。安装后consumer原生20/20（run-1790782988036）和SDK/CLI/MCP WebView14项（webview-parity/run-1790783077558）通过，closed/routesUnchanged=true，cleanupErrors=[]。消费者执行模块来自安装后的tgz；源码路径只用于DemoAPK及helper来源只读核对。

三平台桌面最后重验结果继续记录；iOS/Harmony仍缺Bilibili模拟器App，不将Demo或“未安装”阻断UI当成业务通过。完整Bilibili广告Mock/曝光/点击链、指定Android用户CA授权、其他耐久与同条件上游性能、文件/日志API及完整桌面业务门槛仍未完成。

最终三平台Mac工作空间 packaged-final-platforms/report.json：status=passed、closed=true、pageErrors=[]；只选择Android emulator-5560、iOS C341D1E4-D9A3-4336-BBF0-891F2AE0D3F4、Harmony127.0.0.1:5555。iOS/Harmony明确missingAppBlocked/webviewUnavailable，无不可用通道操作。最终17个源文件哈希与父级复核记录相同，git diff --check通过；没有Git提交/推送或外部状态修改。
