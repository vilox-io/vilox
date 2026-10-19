package providers

import (
	"bytes"
	"encoding/binary"
	"io"
	"testing"
)

func TestPinnedScrcpy5SessionAndFrameMetadata(t *testing.T) {
	var wire bytes.Buffer
	wire.WriteByte(0)
	wire.Write(make([]byte, 64))
	binary.Write(&wire, binary.BigEndian, uint32(0x68323634))
	binary.Write(&wire, binary.BigEndian, uint32(0x80000000))
	binary.Write(&wire, binary.BigEndian, uint32(720))
	binary.Write(&wire, binary.BigEndian, uint32(1280))
	binary.Write(&wire, binary.BigEndian, uint64(1<<62))
	binary.Write(&wire, binary.BigEndian, uint32(4))
	wire.Write([]byte{0, 0, 1, 0x67})
	binary.Write(&wire, binary.BigEndian, uint64(1<<61|12345))
	binary.Write(&wire, binary.BigEndian, uint32(3))
	wire.Write([]byte{1, 2, 3})
	reader, e := NewVideoReader(io.NopCloser(&wire))
	if e != nil {
		t.Fatal(e)
	}
	session, e := reader.Next()
	if e != nil || !session.Session || session.Width != 720 || session.Height != 1280 {
		t.Fatal(e, session)
	}
	config, e := reader.Next()
	if e != nil || !config.Config || config.Key {
		t.Fatal(e, config)
	}
	frame, e := reader.Next()
	if e != nil || !frame.Key || frame.PTS != "12345" || frame.Seq != "3" {
		t.Fatal(e, frame)
	}
}
func TestPreviewRejectsUnknownCodecAndOversizeFrame(t *testing.T) {
	wire := make([]byte, 69)
	if _, e := NewVideoReader(io.NopCloser(bytes.NewReader(wire))); e == nil {
		t.Fatal("unknown codec accepted")
	}
	binary.BigEndian.PutUint32(wire[65:], 0x68323634)
	var all bytes.Buffer
	all.Write(wire)
	binary.Write(&all, binary.BigEndian, uint64(0))
	binary.Write(&all, binary.BigEndian, uint32(16<<20))
	reader, e := NewVideoReader(io.NopCloser(&all))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = reader.Next(); e == nil {
		t.Fatal("oversize accepted")
	}
}
