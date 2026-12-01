package api

import (
	"context"
	"dev.vilox/engine/internal/errs"
	"encoding/json"
	"errors"
	"net/http"

	"dev.vilox/engine/internal/authority"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/evidence"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/orchestrator"
	"dev.vilox/engine/internal/store"
	"dev.vilox/engine/internal/workersup"
)

func (s *Server) writeMutationFailure(w http.ResponseWriter, operation contracts.APIResponse, code string) {
	response := s.response(nil, errors.New(code))
	// This receipt contains only MockSet identity and per-target outcomes. Keep
	// it even if sealing/storing the request result also fails; never copy a
	// generic successful result, which may contain a delegated credential.
	if operation.Error.Code == "NETWORK_APPLY_RECEIPT_NOT_DURABLE" {
		response.Error.Data = map[string]any{"operationError": operation.Error}
	}
	if operation.Error.Code == "APP_OPERATION_RESULT_UNCONFIRMED" {
		response.Error.Data = operation.Error.Data
	}
	// A terminal App operation reports its platform failure code rather than
	// the transport uncertainty code. Preserve its locator and failure detail
	// when saving the request receipt itself is what failed.
	if data, ok := operation.Error.Data.(map[string]any); ok {
		if _, ok := data["operationId"].(string); ok {
			response.Error.Data = data
		}
	}
	if op, ok := operation.Result.(contracts.AppOperation); ok && op.OperationID != "" {
		response.Error.Data = map[string]any{"operationId": op.OperationID}
	}
	if data, ok := operation.Error.Data.(map[string]any); ok {
		if receipt, ok := data["reportExport"].(contracts.ExportFailureReceipt); ok {
			response.Error.Data = map[string]any{"reportExport": receipt}
		}
	}
	if archive, ok := operation.Result.(contracts.ReportArchive); ok && archive.ArchiveID != "" {
		// The descriptor was published even if the request receipt was not.
		// Preserve only its cleanup identity, never claim a successful export.
		response.Error.Data = map[string]any{"reportExport": contracts.ExportFailureReceipt{ArchiveID: archive.ArchiveID, RunID: archive.RunID, Retired: false}}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusServiceUnavailable)
	json.NewEncoder(w).Encode(response)
}

// Evidence memory stays reserved until the HTTP writer has consumed the
// encoded response, including client-disconnect and encoding-error paths.
type ownedResponse struct {
	value   any
	release func()
}

func (s *Server) response(result any, e error) contracts.APIResponse {
	seq, _ := s.Store.Seq(context.Background())
	if e == nil {
		if page, ok := result.(contracts.RunTracePage); ok {
			seq = page.AsOf
		}
		if snapshot, ok := result.(map[string]any); ok {
			if cursor, ok := snapshot["asOf"].(string); ok {
				seq = cursor
			}
		}
		return contracts.APIResponse{Result: result, AsOf: seq}
	}
	code := errs.CodeOf(e)
	if code == "" {
		code = "OPERATION_FAILED"
	}
	data := any(nil)
	var exportErr *evidence.ExportFailure
	if errors.As(e, &exportErr) {
		data = map[string]any{"reportExport": exportErr.Receipt}
	}
	var admissionErr *appAdmissionError
	if errors.As(e, &admissionErr) {
		data = map[string]any{"appAdmission": "rejected_before_effect"}
	}
	var appErr *appOperationError
	if errors.As(e, &appErr) {
		fields := map[string]any{"operationId": appErr.operationID, "state": appErr.state}
		if appErr.code != "" {
			fields["errorCode"] = appErr.code
		}
		if appErr.detail != "" {
			fields["errorDetail"] = appErr.detail
		}
		data = fields
	}
	var applyErr *netplane.ApplyError
	if errors.As(e, &applyErr) {
		code = applyErr.Error()
		return contracts.APIResponse{Error: contracts.APIError{Code: code, Message: publicMessage(code), Data: map[string]any{"receipt": applyErr.Receipt, "receiptPersisted": false}}, AsOf: seq}
	}
	var verificationErr *orchestrator.VerificationError
	if errors.As(e, &verificationErr) {
		data = map[string]any{"verificationId": verificationErr.VerificationID, "state": verificationErr.State}
	}
	var routeErr *routePreparationError
	if errors.As(e, &routeErr) {
		code = "PROXY_ROUTE_PREPARATION_FAILED"
		data = map[string]any{"sessionId": routeErr.sessionID, "route": routeErr.route, "causeCode": routeErr.causeCode()}
	}
	var captureErr *netplane.CapturePreparationError
	if errors.As(e, &captureErr) {
		code = captureErr.Code
		data = map[string]any{"session": captureErr.Session}
	}
	var a *authority.Error
	if errors.As(e, &a) {
		code = a.Code
		data = map[string]any{"operationId": a.InputID, "settlement": a.Settlement, "notAdmitted": a.NotAdmitted}
	}
	var author *workersup.AuthorError
	if errors.As(e, &author) {
		code = author.Code
		data = map[string]any{"authorError": author}
	}
	var collection *workersup.CollectionError
	if errors.As(e, &collection) {
		return contracts.APIResponse{Error: contracts.APIError{Code: collection.Error(), Message: collection.PublicMessage(), Data: data}, AsOf: seq}
	}
	if errors.Is(e, store.ErrNotFound) {
		code = "NOT_FOUND"
	}
	if errors.Is(e, store.ErrConflict) {
		code = "REVISION_CONFLICT"
	}

	return contracts.APIResponse{Error: contracts.APIError{Code: code, Message: publicMessage(code), Data: data}, AsOf: seq}
}
func publicMessage(code string) string {
	messages := map[string]string{"DYNAMIC_ASSET_REQUIRES_EXPLICIT_CONFIG_ASSETS": "动态资产引用需要在 vilox.config.ts 的 assets 数组中显式列出完整文件集合。", "INVALID_EXPLICIT_ASSET_CLOSURE": "assets 必须是工作区内文件路径组成的数组。", "NATIVE_EXECUTION_INTERRUPTED": "本次执行已中断；恢复连接后可从用例开头重新运行。", "INPUT_FENCED": "设备已隔离，未准入本次输入。", "MANUAL_NETWORK_BUSY": "手工网络会话占用中。", "CAPABILITY_UNVERIFIED": "原生能力尚未通过设备验证。", "NOT_FOUND": "对象不存在。", "FORBIDDEN": "没有此操作的权限。"}
	messages["HOLD_NOT_ACTIVE"] = "当前控制会话未处于活动状态，无法执行本次操作。请检查并重新获取控制。"
	messages["NATIVE_SESSION_DRAIN_UNCONFIRMED"] = "未能在时限内确认原执行器已停止。原操作结果保留，设备暂不接收新输入。"
	messages["HARMONY_AA_OBSERVER_RETIREMENT_UNCONFIRMED"] = "鸿蒙旧执行进程仍未确认退出。原操作已保留，Vilox 不会重发退出命令。"
	messages["HARMONY_AA_OBSERVER_IDENTITY_REJECTED"] = "手机未能确认旧执行进程的身份，没有发送退出信号。设备暂不接收新输入。"
	messages["HARMONY_AA_OBSERVER_SIGNAL_REJECTED"] = "手机拒绝了发给旧执行进程的退出信号。设备暂不接收新输入。"
	messages["CURRENT_PREPARATION_REQUIRED"] = "此设备尚未为当前工作区准备执行器。请先在设备页完成当前工作区的接入准备，再继续。"
	messages["ANDROID_WEBVIEW_DEBUGGABLE_APP_REQUIRED"] = "当前 Android 包未开启应用调试，无法确认 WebView 调试连接的归属。请安装开启 debuggable 的验收包后重试。"
	messages["EXECUTOR_REQUIRES_PREPARATION_LIFECYCLE"] = "请通过设备接入准备或断开执行连接；iOS Agent 使用包含 App、VPN 扩展和执行组件的完整安装清单，执行连接由设备准备流程管理。"
	messages["IOS_PHYSICAL_COREDEVICE_UNAVAILABLE"] = "Apple 已识别这台 iPhone，但当前调试连接不可用。请接回 USB 或恢复 Apple 无线调试，然后核对原操作。"
	messages["IOS_PHYSICAL_COREDEVICE_NOT_READY"] = "Apple 已识别这台 iPhone，但尚未确认已配对且调试连接就绪。请查看当前设备连接状态。"
	messages["IOS_DEVICE_ROUTE_UNCONFIRMED"] = "尚未确认这台 iOS 设备的 Apple 执行连接，请检查当前连接与配对状态后重新核对。"
	messages["IOS_DEVICE_ROUTE_MISMATCH"] = "所选或记录的 iOS 执行路由与 Apple 当前实际连接不一致。请核对当前 USB／无线连接；Vilox 不会强制切换 Apple 的载体。"
	messages["IOS_USES_PAIRED_COREDEVICE_CARRIER"] = "iOS 执行连接由 Apple 管理；真机准备仅接受 USB（usb）或无线（network）要求，并在启动前核对实际连接。"
	messages["REVISION_CONFLICT"] = "草稿已被修改，请重新读取并核对本地编辑后再提交。"
	messages["CASE_DRAFT_REVISION_REQUIRED"] = "请先读取当前草稿版本，再试跑、导出或冻结。"
	messages["CASE_CONTEXT_DECLARATIONS_REQUIRED"] = "草稿缺少源码和知识库的引用声明，请重新保存后继续。"
	messages["CASE_BASE_REQUIRES_FLOW"] = "智能续写需要 Flow 草稿；TypeScript 用例请在原模块中编辑并重新收集。"
	messages["UNSCOPED_MOCK_RULES_UNSUPPORTED"] = "Mock 规则必须放在具名 scope 中；项目配置和 MockSet 不支持顶层 rules。"
	messages["INVALID_MOCK_SCOPES"] = "Mock scopes 必须是具名规则数组组成的对象，规则必须是对象。"
	messages["INVALID_MOCK_CONFIG"] = "项目和请求配置必须是对象。"
	messages["INVALID_MOCKSET"] = "MockSet 的根节点必须是对象。"
	messages["BASELINE_SOURCE_INVALID"] = "基线来源文件、原批准引用或截图字节不一致；未批准或导入。"
	messages["BASELINE_RECORD_INVALID"] = "当前本地基线记录或原截图引用无效；未生成来源文件。"
	messages["COVERAGE_PATH_INVALID"] = "请选择当前项目内的 coverage JSON 文件。"
	messages["COVERAGE_SOURCE_READ_FAILED"] = "无法读取项目中的覆盖来源文件，请检查路径与访问权限。"
	messages["COVERAGE_SOURCE_MUST_BE_FILE"] = "覆盖来源必须是可读取的普通文件。"
	messages["COVERAGE_BUDGET_EXCEEDED"] = "覆盖来源超过当前文档读取容量，请按需求范围拆分来源文件。"
	messages["COVERAGE_MANIFEST_INVALID"] = "覆盖 JSON 格式无效，请核对字段、类型和重复键。"
	messages["COVERAGE_MANIFEST_DUPLICATE_ID"] = "覆盖来源、需求或同一需求下的变体 ID 重复。"
	messages["COVERAGE_MANIFEST_SOURCE_REF_INVALID"] = "需求引用了未声明的来源 ID。"
	messages["COVERAGE_MANIFEST_PARENT_INVALID"] = "需求引用了不存在的父需求 ID。"
	messages["COVERAGE_MANIFEST_PARENT_CYCLE"] = "需求的父子引用形成了循环。"
	messages["COVERAGE_READINESS_REASON_REQUIRED"] = "待确认、冲突或不适用的变体必须说明原因。"
	messages["COVERAGE_SOURCE_CHANGED"] = "覆盖源文件已在预览后变化，请重新预览并核对。"
	messages["COVERAGE_REVISION_CONFLICT"] = "覆盖索引已有新版本，请重新预览版本差异后再导入。"
	messages["COVERAGE_REVISION_INVALID"] = "覆盖索引版本记录不完整或不一致，请保留原记录并检查。"
	messages["COVERAGE_RUN_SCOPE_INVALID"] = "所选运行不属于当前工作区，未关联到覆盖矩阵。"
	messages["COVERAGE_RUN_SELECTION_INVALID"] = "所选运行记录无效，请核对明确的 run IDs。"
	messages["HOST_CA_NOT_CONFIGURED"] = "本机测试 CA 尚未创建；建立网络会话时才会创建，读取证书不会创建它。"
	messages["HOST_CA_CORRUPT"] = "本机测试 CA 无效；原证书记录保留，未自动替换。"
	messages["HOST_CA_NOT_YET_VALID"] = "本机测试 CA 尚未到生效时间，不能用于 HTTPS 捕获。"
	messages["HOST_CA_EXPIRED"] = "本机测试 CA 已过期，不能用于 HTTPS 捕获；未自动更换证书。"
	messages["HOST_CA_KEY_UNSUPPORTED"] = "本机测试 CA 的密钥类型不受支持，未自动替换。"
	messages["HOST_CA_KEY_MISMATCH"] = "本机测试 CA 的证书与密钥不匹配，未自动替换。"
	messages["NETWORK_CAPTURE_CONTROL_SOURCE_UNAVAILABLE"] = "设备调试连接当前不可用，抓包来源和关闭结果尚未确认。恢复连接后可继续核对。"
	messages["ANDROID_WIRELESS_CONNECT_COMMAND_UNCONFIRMED"] = "手机无线连接结果尚未确认，请检查无线调试是否开启，并查看这次连接的结果。"
	messages["ANDROID_WIRELESS_TRANSPORT_UNCONFIRMED"] = "无线服务已找到，但尚未建立可用的调试连接，请检查手机授权和网络状态。"
	messages["ANDROID_WIRELESS_HARDWARE_IDENTITY_UNCONFIRMED"] = "无线调试连接已出现，但尚未确认手机身份，请检查手机上的调试授权。"
	messages["ANDROID_WIRELESS_PHYSICAL_TARGET_REQUIRED"] = "所选无线服务尚未确认为安卓真机，请选择手机实际广播的连接服务。"
	messages["ANDROID_WIRELESS_INVENTORY_PUBLISH_UNCONFIRMED"] = "无线连接已出现，但设备清单尚未确认更新，请刷新设备状态并查看这次连接的结果。"
	messages["ANDROID_WIRELESS_BINDING_UNCONFIRMED"] = "尚未确认所选无线服务与手机属于同一连接，请刷新发现并核对设备。"
	if m := messages[code]; m != "" {
		return m
	}
	return code
}
func (s *Server) write(w http.ResponseWriter, result any, e error, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(s.response(result, e))
}
