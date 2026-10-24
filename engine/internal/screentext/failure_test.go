package screentext

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestNativeRecognitionFailureKeepsExactProviderIdentity(t *testing.T) {
	_, err := decodeRecognition(context.Background(), []byte(`{"error":"SCREEN_TEXT_RECOGNITION_FAILED","nativeDomain":"TextRecognition.CRImageReaderError","nativeCode":"-9223372036854775808"}`))
	var native *RecognitionError
	if !errors.As(err, &native) || err.Error() != "SCREEN_TEXT_RECOGNITION_FAILED" || native.NativeDomain != "TextRecognition.CRImageReaderError" || native.NativeCode != "-9223372036854775808" || native.Cause != nil {
		t.Fatal("native failure became a result or lost its original identity", err)
	}
}

func TestNativeRecognitionCancellationKeepsContextAndDetails(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	_, err := decodeRecognition(ctx, []byte(`{"error":"SCREEN_TEXT_CANCELLED","nativeDomain":"Swift.CancellationError","nativeCode":"1"}`))
	var native *RecognitionError
	if !errors.Is(err, context.DeadlineExceeded) || !errors.As(err, &native) || native.NativeCode != "1" || err.Error() != context.DeadlineExceeded.Error() {
		t.Fatal("native diagnostics changed cancellation settlement", err)
	}
	if _, err = decodeRecognition(ctx, []byte(`{"lines":`)); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("invalid cancelled output lost the original deadline", err)
	}
}

func TestNativeRecognitionFailureCannotMasqueradeAsSuccess(t *testing.T) {
	for _, raw := range []string{
		`null`,
		`{}`,
		`{"lines":null}`,
		`{"error":"SCREEN_TEXT_RECOGNITION_FAILED","lines":[]}`,
		`{"nativeDomain":"Vision","nativeCode":"1","lines":[]}`,
		`{"error":"SCREEN_TEXT_RECOGNITION_FAILED","nativeDomain":"Vision","nativeCode":"01"}`,
		`{"error":"SCREEN_TEXT_RECOGNITION_FAILED","nativeDomain":"Vision","nativeCode":"9223372036854775808"}`,
		`{"error":"SCREEN_TEXT_RECOGNITION_FAILED","nativeCode":"1"}`,
		`{"error":"SCREEN_TEXT_RECOGNITION_FAILED","nativeDomain":"` + strings.Repeat("x", 257) + `","nativeCode":"1"}`,
	} {
		if _, err := decodeRecognition(context.Background(), []byte(raw)); err == nil || err.Error() != "SCREEN_TEXT_RESULT_INVALID" {
			t.Fatal("malformed native diagnostics were accepted", err)
		}
	}
	if lines, err := decodeRecognition(context.Background(), []byte(`{"lines":[]}`)); err != nil || lines == nil || len(lines) != 0 {
		t.Fatal("a real empty recognition result was rejected", lines, err)
	}
}
