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
		data = map[string]any{"operationId": appErr.operationID, "state": appErr.state}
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
		data = map[string]any{"sessionId": routeErr.sessionID, "route": routeErr.route}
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
	messages["REVISION_CONFLICT"] = "草稿已被修改，请重新读取并核对本地编辑后再提交。"
	messages["CASE_DRAFT_REVISION_REQUIRED"] = "请先读取当前草稿版本，再试跑、导出或冻结。"
	messages["CASE_CONTEXT_DECLARATIONS_REQUIRED"] = "草稿缺少源码和知识库的引用声明，请重新保存后继续。"
	messages["CASE_BASE_REQUIRES_FLOW"] = "智能续写需要 Flow 草稿；TypeScript 用例请在原模块中编辑并重新收集。"
	messages["UNSCOPED_MOCK_RULES_UNSUPPORTED"] = "Mock 规则必须放在具名 scope 中；项目配置和 MockSet 不支持顶层 rules。"
	messages["INVALID_MOCK_SCOPES"] = "Mock scopes 必须是具名规则数组组成的对象，规则必须是对象。"
	messages["INVALID_MOCK_CONFIG"] = "项目和请求配置必须是对象。"
	messages["INVALID_MOCKSET"] = "MockSet 的根节点必须是对象。"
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
