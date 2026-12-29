package api

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/vilox-io/vilox-device/errs"
	"net/http"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/store"
	"github.com/vilox-io/vilox/engine/internal/workersup"
)

// Evidence memory stays reserved until the HTTP writer has consumed the
// encoded response, including client-disconnect and encoding-error paths.
type ownedResponse struct {
	value   any
	release func()
}

func (s *Server) response(result any, e error, seq string) contracts.APIResponse {
	if seq == "" {
		seq, _ = s.Store.Seq(context.Background())
	}
	if e == nil {
		// A run's own asOf is its snapshot time. Only the event store supplies
		// the outer cursor consumed by Studio's event stream.
		return contracts.APIResponse{Result: result, AsOf: seq}
	}
	code := errs.CodeOf(e)
	if code == "" {
		code = "OPERATION_FAILED"
	}
	data := any(nil)
	var carrier interface{ OutcomeData() any }
	if errors.As(e, &carrier) {
		data = carrier.OutcomeData()
	}
	stepIndex := int64(0)
	var indexed interface{ StepIndex() int }
	if errors.As(e, &indexed) {
		stepIndex = int64(indexed.StepIndex())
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

	message := publicMessage(code)
	if message == code {
		if message = errs.Detail(e); message == "" {
			// A coded error that carries its detail only in the wrapped cause
			// (never command output or secrets) still gives the operator the
			// actionable remediation instead of a bare code.
			var coded interface{ Unwrap() error }
			if errors.As(e, &coded) {
				if cause := coded.Unwrap(); cause != nil && errs.CodeOf(cause) == "" {
					message = cause.Error()
				}
			}
		}
		if message == "" {
			message = code
		}
	}
	return contracts.APIResponse{Error: contracts.APIError{Code: code, Message: message, Data: data, StepIndex: stepIndex}, AsOf: seq}
}
func publicMessage(code string) string {
	messages := map[string]string{"NATIVE_EXECUTION_INTERRUPTED": "本次执行已中断；恢复连接后可从用例开头重新运行。", "NOT_FOUND": "对象不存在。", "FORBIDDEN": "没有此操作的权限。"}
	messages["DEVICE_OBSERVATION_EXECUTING"] = "设备正在执行用例，当前还没有可展示的执行证据快照；界面树和截图会在执行产生校验证据后恢复可读。"
	messages["ANDROID_WEBVIEW_DEBUGGABLE_APP_REQUIRED"] = "当前 Android 包未开启应用调试，无法确认 WebView 调试连接的归属。请安装开启 debuggable 的验收包后重试。"
	messages["REVISION_CONFLICT"] = "草稿已被修改，请重新读取并核对本地编辑后再提交。"
	messages["CASE_VERSION_REQUIRED"] = "编辑前请先读取用例并传入 expectedVersion，新建文件请指定 createOnly。"
	messages["CASE_VERSION_CONFLICT"] = "用例已被修改或移除，请保留本地编辑，重新读取并核对后再保存。"
	messages["UNSCOPED_MOCK_RULES_UNSUPPORTED"] = "Mock 规则必须放在具名 scope 中；项目配置和 MockSet 不支持顶层 rules。"
	messages["INVALID_MOCK_SCOPES"] = "Mock scopes 必须是具名规则数组组成的对象，规则必须是对象。"
	messages["INVALID_MOCK_CONFIG"] = "项目和请求配置必须是对象。"
	messages["INVALID_MOCKSET"] = "MockSet 的根节点必须是对象。"
	messages["HOST_CA_CORRUPT"] = "本机测试 CA 无效；原证书记录保留，未自动替换。"
	messages["HOST_CA_NOT_YET_VALID"] = "本机测试 CA 尚未到生效时间，不能用于 HTTPS 捕获。"
	messages["HOST_CA_EXPIRED"] = "本机测试 CA 已过期，不能用于 HTTPS 捕获；未自动更换证书。"
	messages["HOST_CA_KEY_UNSUPPORTED"] = "本机测试 CA 的密钥类型不受支持，未自动替换。"
	messages["HOST_CA_KEY_MISMATCH"] = "本机测试 CA 的证书与密钥不匹配，未自动替换。"
	messages["ANDROID_WIRELESS_PHYSICAL_TARGET_REQUIRED"] = "所选无线服务尚未确认为安卓真机，请选择手机实际广播的连接服务。"
	if m := messages[code]; m != "" {
		return m
	}
	return code
}
func (s *Server) write(w http.ResponseWriter, result any, e error, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(s.response(result, e, ""))
}
