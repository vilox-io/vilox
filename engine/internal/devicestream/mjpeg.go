package devicestream

import (
	"errors"
	"io"
	"mime/multipart"
)

const maxMJPEGFrame = 16 << 20

type MJPEGReader struct {
	parts *multipart.Reader
}

func NewMJPEGReader(reader io.Reader, boundary string) *MJPEGReader {
	return &MJPEGReader{parts: multipart.NewReader(reader, boundary)}
}

func (r *MJPEGReader) Next() ([]byte, error) {
	for {
		part, err := r.parts.NextPart()
		if err != nil {
			return nil, err
		}
		if part.Header.Get("Content-Type") != "image/jpeg" {
			_, _ = io.Copy(io.Discard, part)
			_ = part.Close()
			continue
		}
		frame, err := io.ReadAll(io.LimitReader(part, maxMJPEGFrame+1))
		closeErr := part.Close()
		if err != nil || closeErr != nil {
			return nil, errors.Join(err, closeErr)
		}
		if len(frame) == 0 || len(frame) > maxMJPEGFrame {
			return nil, errors.New("DEVICE_MJPEG_FRAME_INVALID")
		}
		return frame, nil
	}
}
