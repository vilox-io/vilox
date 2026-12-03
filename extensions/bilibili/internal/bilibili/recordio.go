// Package bilibili decodes Neuron RecordIO analytics batches and infoc.AppEvent
// payloads without owning network capture or device state.
package bilibili

import (
	"bytes"
	"encoding/binary"
	"errors"
	"unicode/utf8"
)

// RecordIO framing used by Neuron analytics uploads:
//
//	"RDIO" | uint32 BE (bit31 = has metadata, low 31 bits = size) | CRC8(size word) | payload
//
// A metadata payload starts with repeated
// [1-byte name length][name][uint32 BE (bit31 = more metadata, size)][value].
const (
	recordMagic    = "RDIO"
	recordHeadSize = 9
	metaBit        = uint32(1) << 31
	maxRecordSize  = 1 << 26
)

var crc8Table = [256]byte{
	0xEA, 0xD4, 0x96, 0xA8, 0x12, 0x2C, 0x6E, 0x50, 0x7F, 0x41, 0x03, 0x3D, 0x87, 0xB9, 0xFB, 0xC5,
	0xA5, 0x9B, 0xD9, 0xE7, 0x5D, 0x63, 0x21, 0x1F, 0x30, 0x0E, 0x4C, 0x72, 0xC8, 0xF6, 0xB4, 0x8A,
	0x74, 0x4A, 0x08, 0x36, 0x8C, 0xB2, 0xF0, 0xCE, 0xE1, 0xDF, 0x9D, 0xA3, 0x19, 0x27, 0x65, 0x5B,
	0x3B, 0x05, 0x47, 0x79, 0xC3, 0xFD, 0xBF, 0x81, 0xAE, 0x90, 0xD2, 0xEC, 0x56, 0x68, 0x2A, 0x14,
	0xB3, 0x8D, 0xCF, 0xF1, 0x4B, 0x75, 0x37, 0x09, 0x26, 0x18, 0x5A, 0x64, 0xDE, 0xE0, 0xA2, 0x9C,
	0xFC, 0xC2, 0x80, 0xBE, 0x04, 0x3A, 0x78, 0x46, 0x69, 0x57, 0x15, 0x2B, 0x91, 0xAF, 0xED, 0xD3,
	0x2D, 0x13, 0x51, 0x6F, 0xD5, 0xEB, 0xA9, 0x97, 0xB8, 0x86, 0xC4, 0xFA, 0x40, 0x7E, 0x3C, 0x02,
	0x62, 0x5C, 0x1E, 0x20, 0x9A, 0xA4, 0xE6, 0xD8, 0xF7, 0xC9, 0x8B, 0xB5, 0x0F, 0x31, 0x73, 0x4D,
	0x58, 0x66, 0x24, 0x1A, 0xA0, 0x9E, 0xDC, 0xE2, 0xCD, 0xF3, 0xB1, 0x8F, 0x35, 0x0B, 0x49, 0x77,
	0x17, 0x29, 0x6B, 0x55, 0xEF, 0xD1, 0x93, 0xAD, 0x82, 0xBC, 0xFE, 0xC0, 0x7A, 0x44, 0x06, 0x38,
	0xC6, 0xF8, 0xBA, 0x84, 0x3E, 0x00, 0x42, 0x7C, 0x53, 0x6D, 0x2F, 0x11, 0xAB, 0x95, 0xD7, 0xE9,
	0x89, 0xB7, 0xF5, 0xCB, 0x71, 0x4F, 0x0D, 0x33, 0x1C, 0x22, 0x60, 0x5E, 0xE4, 0xDA, 0x98, 0xA6,
	0x01, 0x3F, 0x7D, 0x43, 0xF9, 0xC7, 0x85, 0xBB, 0x94, 0xAA, 0xE8, 0xD6, 0x6C, 0x52, 0x10, 0x2E,
	0x4E, 0x70, 0x32, 0x0C, 0xB6, 0x88, 0xCA, 0xF4, 0xDB, 0xE5, 0xA7, 0x99, 0x23, 0x1D, 0x5F, 0x61,
	0x9F, 0xA1, 0xE3, 0xDD, 0x67, 0x59, 0x1B, 0x25, 0x0A, 0x34, 0x76, 0x48, 0xF2, 0xCC, 0x8E, 0xB0,
	0xD0, 0xEE, 0xAC, 0x92, 0x28, 0x16, 0x54, 0x6A, 0x45, 0x7B, 0x39, 0x07, 0xBD, 0x83, 0xC1, 0xFF,
}

func sizeChecksum(word uint32) byte {
	crc := byte(0)
	for shift := 0; shift < 32; shift += 8 {
		crc = crc8Table[crc^byte(word>>shift)]
	}
	return crc
}

// Record is one decoded RecordIO entry.
type Record struct {
	Offset  int               `json:"offset"`
	Meta    map[string][]byte `json:"meta,omitempty"`
	Payload []byte            `json:"payload"`
}

// RecordIOIssue identifies rejected bytes in a complete RecordIO message.
// Expected is set for truncation and includes the header. Size is the number
// of bytes actually present. Offsets and sizes refer to the original input.
type RecordIOIssue struct {
	Kind     RecordIOIssueKind `json:"kind"`
	Offset   int               `json:"offset"`
	Size     int               `json:"size"`
	Expected int               `json:"expected,omitempty"`
}

type RecordIOIssueKind string

const (
	RecordIOInvalidHeader   RecordIOIssueKind = "invalid_header"
	RecordIOInvalidMetadata RecordIOIssueKind = "invalid_metadata"
	RecordIOTruncatedHeader RecordIOIssueKind = "truncated_header"
	RecordIOTruncatedRecord RecordIOIssueKind = "truncated_record"
)

// RecordIOResult reports complete records and every rejected region. Skipped
// counts corrupt bytes; a truncated suffix is reported in Issues separately.
// Payloads and metadata values alias the input, which must remain unchanged.
type RecordIOResult struct {
	Records []Record        `json:"records"`
	Skipped int             `json:"skipped"`
	Issues  []RecordIOIssue `json:"issues,omitempty"`
}

var errMetadata = errors.New("NEURON_RECORD_METADATA_INVALID")

// ReadRecordIO decodes a complete message, not an incremental stream. It
// resynchronises after corrupt headers, but a valid header owns its declared
// payload: an incomplete payload is never shortened or scanned for magic.
// A truncated suffix ends decoding and is reported without accepting a record.
// Stream callers must assemble a complete message before calling this function.
func ReadRecordIO(data []byte) RecordIOResult {
	result := RecordIOResult{Records: []Record{}}
	offset := 0
	for offset < len(data) {
		if len(data)-offset < recordHeadSize {
			tail := data[offset:]
			magicSize := min(len(tail), len(recordMagic))
			if bytes.Equal(tail[:magicSize], []byte(recordMagic)[:magicSize]) {
				result.Issues = append(result.Issues, RecordIOIssue{Kind: RecordIOTruncatedHeader, Offset: offset, Size: len(tail), Expected: recordHeadSize})
				break
			}
			next := resync(data, offset)
			result.Issues = append(result.Issues, RecordIOIssue{Kind: RecordIOInvalidHeader, Offset: offset, Size: next - offset})
			result.Skipped += next - offset
			offset = next
			continue
		}
		head := data[offset : offset+recordHeadSize]
		word := binary.BigEndian.Uint32(head[4:8])
		size := int(word &^ metaBit)
		if string(head[:4]) != recordMagic || sizeChecksum(word) != head[8] || size > maxRecordSize {
			next := resync(data, offset)
			result.Issues = append(result.Issues, RecordIOIssue{Kind: RecordIOInvalidHeader, Offset: offset, Size: next - offset})
			result.Skipped += next - offset
			offset = next
			continue
		}
		start := offset + recordHeadSize
		end := start + size
		if end > len(data) {
			result.Issues = append(result.Issues, RecordIOIssue{Kind: RecordIOTruncatedRecord, Offset: offset, Size: len(data) - offset, Expected: recordHeadSize + size})
			break
		}
		body := data[start:end]
		record := Record{Offset: offset, Payload: body}
		offset = end
		if word&metaBit != 0 {
			meta, payload, err := parseMeta(body)
			if err != nil {
				result.Issues = append(result.Issues, RecordIOIssue{Kind: RecordIOInvalidMetadata, Offset: record.Offset, Size: recordHeadSize + len(body)})
				result.Skipped += recordHeadSize + len(body)
				continue
			}
			record.Meta, record.Payload = meta, payload
		}
		result.Records = append(result.Records, record)
	}
	return result
}

func resync(data []byte, offset int) int {
	for offset++; offset < len(data); offset++ {
		magicSize := min(len(data)-offset, len(recordMagic))
		if bytes.Equal(data[offset:offset+magicSize], []byte(recordMagic)[:magicSize]) {
			break
		}
	}
	return offset
}

func parseMeta(data []byte) (map[string][]byte, []byte, error) {
	meta := map[string][]byte{}
	i := 0
	for more := true; more; {
		if i >= len(data) {
			return nil, nil, errMetadata
		}
		nameSize := int(data[i])
		i++
		if i+nameSize+4 > len(data) {
			return nil, nil, errMetadata
		}
		name := data[i : i+nameSize]
		if !utf8.Valid(name) {
			return nil, nil, errMetadata
		}
		i += nameSize
		word := binary.BigEndian.Uint32(data[i : i+4])
		i += 4
		size := int(word &^ metaBit)
		if i+size > len(data) {
			return nil, nil, errMetadata
		}
		meta[string(name)] = data[i : i+size]
		i += size
		more = word&metaBit != 0
	}
	return meta, data[i:], nil
}
