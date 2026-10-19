package providers

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strconv"
)

type VideoPacket struct {
	Seq        string `json:"seq"`
	Codec      string `json:"codec"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	PTS        string `json:"pts"`
	Config     bool   `json:"config"`
	Key        bool   `json:"key"`
	Session    bool   `json:"session"`
	Data       []byte `json:"data"`
	ReceivedAt string `json:"receivedAt"`
}
type VideoReader struct {
	Reader        io.ReadCloser
	Width, Height int
	seq           uint64
}

// scrcpy5.0.1 sends codec-id once, then 12-byte session or frame headers. These flag positions are version-specific.
func NewVideoReader(r io.ReadCloser) (*VideoReader, error) {
	var header [69]byte
	if _, e := io.ReadFull(r, header[:]); e != nil {
		return nil, e
	}
	if header[0] != 0 || binary.BigEndian.Uint32(header[65:69]) != 0x68323634 {
		return nil, errors.New("unexpected pinned scrcpy video header")
	}
	return &VideoReader{Reader: r}, nil
}
func (v *VideoReader) Next() (VideoPacket, error) {
	var header [12]byte
	if _, e := io.ReadFull(v.Reader, header[:]); e != nil {
		return VideoPacket{}, e
	}
	flags := binary.BigEndian.Uint64(header[:8])
	v.seq++
	packet := VideoPacket{Seq: strconv.FormatUint(v.seq, 10), Codec: "h264", Width: v.Width, Height: v.Height, PTS: "0"}
	if flags&(uint64(1)<<63) != 0 {
		v.Width = int(binary.BigEndian.Uint32(header[4:8]))
		v.Height = int(binary.BigEndian.Uint32(header[8:12]))
		if v.Width < 1 || v.Height < 1 || v.Width > 8192 || v.Height > 8192 {
			return packet, errors.New("scrcpy session geometry outside preview budget")
		}
		packet.Width = v.Width
		packet.Height = v.Height
		packet.Session = true
		return packet, nil
	}
	size := int(binary.BigEndian.Uint32(header[8:]))
	if size < 1 || size > 8<<20 {
		return packet, fmt.Errorf("scrcpy packet outside preview budget")
	}
	packet.Config = flags&(uint64(1)<<62) != 0
	packet.Key = flags&(uint64(1)<<61) != 0
	packet.PTS = strconv.FormatUint(flags&((uint64(1)<<61)-1), 10)
	packet.Data = make([]byte, size)
	_, e := io.ReadFull(v.Reader, packet.Data)
	return packet, e
}
func (v *VideoReader) Close() error { return v.Reader.Close() }
