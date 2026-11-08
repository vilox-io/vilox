package main

import (
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"strconv"
)

// Hand-framed gRPC unary endpoint over HTTP/2 cleartext, standard library only.
// The authoritative wire schema is lab/proto/lab.proto.
func (l *Lab) grpcEcho(w http.ResponseWriter, r *http.Request) {
	if r.ProtoMajor != 2 {
		writeJSON(w, 505, map[string]string{"error": "gRPC requires HTTP/2"})
		return
	}
	w.Header().Set("Content-Type", "application/grpc")
	w.Header().Set("Trailer", "Grpc-Status, Grpc-Message")
	msg, err := readGRPCMessage(r.Body)
	if err != nil {
		w.WriteHeader(200)
		w.Header().Set("Grpc-Status", "3") // INVALID_ARGUMENT
		w.Header().Set("Grpc-Message", err.Error())
		return
	}
	text, err := decodeStringField1(msg)
	if err != nil {
		w.WriteHeader(200)
		w.Header().Set("Grpc-Status", "3")
		w.Header().Set("Grpc-Message", err.Error())
		return
	}
	l.mu.Lock()
	l.grpcCalls++
	count := l.grpcCalls
	l.mu.Unlock()
	reply := appendStringField(nil, 1, text)
	reply = append(reply, 2<<3|0) // field 2, varint
	reply = binary.AppendUvarint(reply, uint64(count))
	// Explicitly encode empty optional strings; absence is a different observable fact.
	reply = appendStringField(reply, 3, "")
	reply = appendStringField(reply, 5, "original-choice") // only this selection member is active
	child := appendStringField(nil, 1, "")
	child = appendStringField(child, 2, "keep")
	child = appendStringField(child, 3, "source-stable")
	reply = appendBytesField(reply, 6, child)
	w.WriteHeader(200)
	_, _ = w.Write(frameGRPC(reply))
	w.Header().Set("Grpc-Status", "0")
	w.Header().Set("Grpc-Message", "")
}

func frameGRPC(msg []byte) []byte {
	out := make([]byte, 5, 5+len(msg))
	binary.BigEndian.PutUint32(out[1:], uint32(len(msg)))
	return append(out, msg...)
}

func readGRPCMessage(r io.Reader) ([]byte, error) {
	var prefix [5]byte
	if _, err := io.ReadFull(r, prefix[:]); err != nil {
		return nil, errors.New("missing gRPC message prefix")
	}
	if prefix[0] != 0 {
		return nil, errors.New("compressed messages are not supported")
	}
	n := binary.BigEndian.Uint32(prefix[1:])
	if n > 1<<20 {
		return nil, errors.New("message too large")
	}
	msg := make([]byte, n)
	if _, err := io.ReadFull(r, msg); err != nil {
		return nil, errors.New("truncated gRPC message")
	}
	return msg, nil
}

func appendStringField(b []byte, field int, s string) []byte {
	return appendBytesField(b, field, []byte(s))
}

func appendBytesField(b []byte, field int, value []byte) []byte {
	b = binary.AppendUvarint(b, uint64(field<<3|2))
	b = binary.AppendUvarint(b, uint64(len(value)))
	return append(b, value...)
}

// decodeStringField1 returns field 1 (string) and skips unknown fields.
func decodeStringField1(b []byte) (string, error) {
	out := ""
	for len(b) > 0 {
		tag, n := binary.Uvarint(b)
		if n <= 0 {
			return "", errors.New("bad tag")
		}
		b = b[n:]
		field, wire := tag>>3, tag&7
		switch wire {
		case 0:
			_, n = binary.Uvarint(b)
			if n <= 0 {
				return "", errors.New("bad varint")
			}
			b = b[n:]
		case 1, 5:
			size := 8
			if wire == 5 {
				size = 4
			}
			if len(b) < size {
				return "", errors.New("truncated fixed field")
			}
			b = b[size:]
		case 2:
			l, n := binary.Uvarint(b)
			if n <= 0 || uint64(len(b)-n) < l {
				return "", errors.New("bad length-delimited field")
			}
			if field == 1 {
				out = string(b[n : n+int(l)])
			}
			b = b[n+int(l):]
		default:
			return "", errors.New("unsupported wire type " + strconv.Itoa(int(wire)))
		}
	}
	return out, nil
}
