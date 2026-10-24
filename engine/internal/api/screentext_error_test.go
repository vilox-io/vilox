package api

import (
	"context"
	"dev.vilox/engine/internal/screentext"
	"testing"
)

func TestScreenTextNativeDiagnosticsKeepOriginalOperationCode(t *testing.T) {
	s, _ := testAPI(t)
	for _, cause := range []error{nil, context.DeadlineExceeded} {
		err := &screentext.RecognitionError{OperationCode: "SCREEN_TEXT_RECOGNITION_FAILED", NativeDomain: "TextRecognition.CRImageReaderError", NativeCode: "1", Cause: cause}
		response := s.response(nil, err)
		want := "SCREEN_TEXT_RECOGNITION_FAILED"
		if cause != nil {
			want = "OPERATION_FAILED"
		}
		data, ok := response.Error.Data.(map[string]any)
		if response.Error.Code != want || !ok || data["nativeDomain"] != err.NativeDomain || data["nativeCode"] != "1" || data["cancelled"] != (cause != nil) || response.Result != nil {
			t.Fatal("failure diagnostics altered the original API outcome", response)
		}
	}
}
