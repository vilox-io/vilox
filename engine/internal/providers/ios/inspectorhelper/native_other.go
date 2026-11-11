//go:build !darwin || !cgo

package inspectorhelper

import (
	"context"
	"errors"
)

func Run(context.Context, string) error {
	return errors.New("IOS_WEBINSPECTOR_NATIVE_HOST_UNSUPPORTED")
}
