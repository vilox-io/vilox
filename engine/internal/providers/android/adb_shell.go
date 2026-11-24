package android

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"
)

type adbShellExitError struct {
	status byte
	stderr string
}

func (e *adbShellExitError) Error() string {
	return fmt.Sprintf("ANDROID_ADB_SHELL_FAILED: exit %d: %s", e.status, e.stderr)
}

// readADBShell uses the same selected ADB transport as the native carrier. Shell
// v2 separates stdout, stderr and the device's exit status; a closed stream alone
// is never successful completion. It is available at our minimum Android API 24.
// Callers supply read-only commands; neither refusal nor interruption is retried.
func readADBShell(ctx context.Context, network, server, transport, script string) ([]byte, error) {
	// Preserve the existing read-only ADB command bound, including when its
	// caller has no deadline. A shorter caller deadline still wins.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	conn, err := openADBStream(ctx, network, server, transport, "shell,v2,raw:"+script)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	var stdout, stderr bytes.Buffer
	for {
		var header [5]byte
		if _, err := io.ReadFull(conn, header[:]); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("ANDROID_ADB_SHELL_INCOMPLETE: %w", err)
		}
		size := int64(binary.LittleEndian.Uint32(header[1:]))
		switch header[0] {
		case 1, 2: // ADB stdout and stderr.
			destination := &stdout
			if header[0] == 2 {
				destination = &stderr
			}
			if _, err := io.CopyN(destination, conn, size); err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, fmt.Errorf("ANDROID_ADB_SHELL_INCOMPLETE: %w", err)
			}
		case 3: // ADB exit status is one unsigned byte.
			if size != 1 {
				return nil, errors.New("ANDROID_ADB_SHELL_EXIT_INVALID")
			}
			var status [1]byte
			if _, err := io.ReadFull(conn, status[:]); err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, fmt.Errorf("ANDROID_ADB_SHELL_INCOMPLETE: %w", err)
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if status[0] != 0 {
				return nil, &adbShellExitError{status: status[0], stderr: stderr.String()}
			}
			return stdout.Bytes(), nil
		default:
			return nil, errors.New("ANDROID_ADB_SHELL_PACKET_INVALID")
		}
	}
}
