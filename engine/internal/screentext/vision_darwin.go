//go:build darwin && cgo

package screentext

/*
#cgo LDFLAGS: -framework Foundation -framework Vision -framework ImageIO -framework CoreGraphics
#include "vision.h"
*/
import "C"

import (
	"context"
	"encoding/json"
	"errors"
	"unsafe"
)

func recognize(ctx context.Context, image []byte, config Config) ([]Line, error) {
	raw, err := json.Marshal(config)
	if err != nil {
		return nil, err
	}
	cfg := C.CString(string(raw))
	defer C.free(unsafe.Pointer(cfg))
	request := C.vilox_text_create(cfg)
	if request == nil {
		return nil, errors.New("SCREEN_TEXT_ALLOCATION_FAILED")
	}
	defer C.vilox_text_destroy(request)
	imageBytes := C.CBytes(image)
	defer C.free(imageBytes)
	cancelled := make(chan struct{})
	stopCancel := context.AfterFunc(ctx, func() {
		C.vilox_text_cancel(request)
		close(cancelled)
	})
	// The native request is retained until both recognition and a concurrent
	// cancellation callback have finished. No escaped Go pointer enters Vision.
	defer func() {
		if !stopCancel() {
			<-cancelled
		}
	}()
	output := C.vilox_text_recognize(request, imageBytes, C.size_t(len(image)))
	if output == nil {
		return nil, errors.New("SCREEN_TEXT_ALLOCATION_FAILED")
	}
	defer C.free(unsafe.Pointer(output))
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var result struct {
		Lines []Line `json:"lines"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(C.GoString(output)), &result); err != nil {
		return nil, errors.New("SCREEN_TEXT_RESULT_INVALID")
	}
	if result.Error != "" {
		return nil, errors.New(result.Error)
	}
	return result.Lines, nil
}
