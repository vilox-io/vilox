package devicestream

import (
	"compress/gzip"
	"errors"
	"io"
	"log/slog"
	"os"
)

// The recorder has closed this attempt. Keep the readable original until
// the complete gzip stream has been closed and published.
func compactDeviceLog(path string) {
	if err := compressLog(path); err != nil {
		slog.Warn("compress device log", "error", err)
	}
}

func compressLog(path string) error {
	input, err := os.Open(path)
	if err != nil {
		return err
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil || info.Size() < 256*1024 {
		return err
	}
	tmp := path + ".gz.tmp"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	stream, err := gzip.NewWriterLevel(out, gzip.BestSpeed)
	if err != nil {
		out.Close()
		return err
	}
	_, writeErr := io.Copy(stream, input)
	if err := errors.Join(writeErr, stream.Close(), out.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmp, path+".gz"); err != nil {
		return err
	}
	return os.Remove(path)
}
