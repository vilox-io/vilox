package screentext

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
)

// RecognitionError preserves the provider's failure without changing the
// operation code or turning a cancelled read into a native recognition result.
type RecognitionError struct {
	OperationCode string
	NativeDomain  string
	NativeCode    string
	Cause         error
}

func (e *RecognitionError) Error() string {
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return e.OperationCode
}
func (e *RecognitionError) Unwrap() error { return e.Cause }

func decodeRecognition(ctx context.Context, raw []byte) ([]Line, error) {
	var result struct {
		Lines        *[]Line `json:"lines"`
		Error        string  `json:"error"`
		NativeDomain string  `json:"nativeDomain"`
		NativeCode   string  `json:"nativeCode"`
	}
	if len(raw) > 8<<20 || json.Unmarshal(raw, &result) != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, errors.New("SCREEN_TEXT_RESULT_INVALID")
	}
	if result.NativeDomain != "" || result.NativeCode != "" {
		number, err := strconv.ParseInt(result.NativeCode, 10, 64)
		if result.NativeDomain == "" || len(result.NativeDomain) > 256 || err != nil || strconv.FormatInt(number, 10) != result.NativeCode ||
			(result.Error != "SCREEN_TEXT_RECOGNITION_FAILED" && result.Error != "SCREEN_TEXT_CANCELLED") || result.Lines != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return nil, errors.New("SCREEN_TEXT_RESULT_INVALID")
		}
		return nil, &RecognitionError{OperationCode: result.Error, NativeDomain: result.NativeDomain, NativeCode: result.NativeCode, Cause: ctx.Err()}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if result.Error != "" {
		if result.Lines != nil {
			return nil, errors.New("SCREEN_TEXT_RESULT_INVALID")
		}
		return nil, errors.New(result.Error)
	}
	if result.Lines == nil {
		return nil, errors.New("SCREEN_TEXT_RESULT_INVALID")
	}
	return *result.Lines, nil
}
