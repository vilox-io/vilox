//go:build !darwin || !cgo

package ios

import (
	"context"
	"errors"
	"io"
)

func openNativeInspector(context.Context, string, string) (io.ReadWriteCloser, error) {
	return nil, errors.New("IOS_WEBINSPECTOR_NATIVE_HOST_UNSUPPORTED")
}
