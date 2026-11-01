package workersup

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
)

const maxWorkerFrame = 64 << 20

func readWorkerFrame(reader io.Reader) (map[string]any, error) {
	var header [4]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return nil, err
	}
	length := binary.BigEndian.Uint32(header[:])
	if length == 0 || length > maxWorkerFrame {
		return nil, errors.New("WORKER_INVALID_FRAME")
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(reader, body); err != nil {
		return nil, err
	}
	var value map[string]any
	if err := json.Unmarshal(body, &value); err != nil || value == nil {
		return nil, errors.New("WORKER_INVALID_FRAME")
	}
	return value, nil
}

func writeWorkerFrame(writer io.Writer, value any) error {
	body, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(body) == 0 || len(body) > maxWorkerFrame {
		return errors.New("WORKER_INVALID_FRAME")
	}
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(body)))
	frame := append(header[:], body...)
	for len(frame) > 0 {
		n, err := writer.Write(frame)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		frame = frame[n:]
	}
	return nil
}
