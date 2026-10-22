//go:build !darwin || !cgo

package screentext

import (
	"context"
	"errors"
)

func recognize(context.Context, []byte, Config) ([]Line, error) {
	return nil, errors.New("SCREEN_TEXT_HOST_UNSUPPORTED")
}
