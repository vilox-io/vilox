package bilibili

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"testing"
)

func TestReadRecordIOMatchesReferenceFixtures(t *testing.T) {
	simple, err := os.ReadFile("testdata/recordio_test.io")
	if err != nil {
		t.Fatal(err)
	}
	got := ReadRecordIO(simple)
	if len(got.Records) != 100 || got.Skipped != 0 || len(got.Issues) != 0 {
		t.Fatalf("records=%d skipped=%d issues=%+v", len(got.Records), got.Skipped, got.Issues)
	}
	for _, r := range got.Records {
		if string(r.Payload) != "payload" || string(r.Meta["mk"]) != "meta" || len(r.Meta) != 1 {
			t.Fatalf("record %+v", r)
		}
	}
	// The reference fixture mixes corrupt data with valid records; the
	// reference Python reader recovers exactly 1008 of them.
	ref, err := os.ReadFile("testdata/recordio_ref.io")
	if err != nil {
		t.Fatal(err)
	}
	if n := len(ReadRecordIO(ref).Records); n != 1008 {
		t.Fatalf("recovered %d records, want 1008", n)
	}
}

func recordIOFrame(word uint32, body []byte) []byte {
	head := []byte("RDIO\x00\x00\x00\x00\x00")
	binary.BigEndian.PutUint32(head[4:8], word)
	head[8] = sizeChecksum(word)
	return append(head, body...)
}

func TestReadRecordIORejectsEveryTruncatedPrefix(t *testing.T) {
	frame := recordIOFrame(5, []byte("hello"))
	for length := 1; length < len(frame); length++ {
		t.Run(fmt.Sprint(length), func(t *testing.T) {
			got := ReadRecordIO(frame[:length])
			kind, expected := RecordIOTruncatedHeader, recordHeadSize
			if length >= recordHeadSize {
				kind, expected = RecordIOTruncatedRecord, len(frame)
			}
			if len(got.Records) != 0 || got.Skipped != 0 || len(got.Issues) != 1 {
				t.Fatalf("accepted or lost truncated bytes: %+v", got)
			}
			want := RecordIOIssue{Kind: kind, Size: length, Expected: expected}
			if got.Issues[0] != want {
				t.Fatalf("issue=%+v want=%+v", got.Issues[0], want)
			}
		})
	}
}

func TestReadRecordIOTruncatedPayloadDoesNotResynchronise(t *testing.T) {
	first := recordIOFrame(2, []byte("ok"))
	insidePayload := recordIOFrame(3, []byte("bad"))
	incomplete := recordIOFrame(uint32(len(insidePayload)+1), insidePayload)
	got := ReadRecordIO(append(first, incomplete...))
	if len(got.Records) != 1 || string(got.Records[0].Payload) != "ok" || got.Skipped != 0 || len(got.Issues) != 1 {
		t.Fatalf("nested magic accepted or complete prefix lost: %+v", got)
	}
	want := RecordIOIssue{Kind: RecordIOTruncatedRecord, Offset: len(first), Size: len(incomplete), Expected: len(incomplete) + 1}
	if got.Issues[0] != want {
		t.Fatalf("issue=%+v want=%+v", got.Issues[0], want)
	}
}

func TestReadRecordIOReportsCorruptionAndRecovers(t *testing.T) {
	badCRC := recordIOFrame(1, []byte("x"))
	badCRC[8] ^= 1
	valid := recordIOFrame(2, []byte("ok"))
	for _, tc := range []struct {
		name string
		data []byte
		kind RecordIOIssueKind
	}{
		{"garbage", []byte("garbage"), RecordIOInvalidHeader},
		{"checksum", badCRC, RecordIOInvalidHeader},
		{"size_limit", recordIOFrame(maxRecordSize+1, nil), RecordIOInvalidHeader},
		{"metadata_name", recordIOFrame(metaBit|1, []byte{2}), RecordIOInvalidMetadata},
		{"metadata_value", recordIOFrame(metaBit|6, []byte{1, 'k', 0, 0, 0, 1}), RecordIOInvalidMetadata},
		{"metadata_utf8", recordIOFrame(metaBit|6, []byte{1, 0xff, 0, 0, 0, 0}), RecordIOInvalidMetadata},
		{"metadata_continuation", recordIOFrame(metaBit|6, []byte{1, 'k', 0x80, 0, 0, 0}), RecordIOInvalidMetadata},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ReadRecordIO(append(bytes.Clone(tc.data), valid...))
			if len(got.Records) != 1 || string(got.Records[0].Payload) != "ok" || got.Records[0].Offset != len(tc.data) || got.Skipped != len(tc.data) || len(got.Issues) != 1 {
				t.Fatalf("recovery=%+v", got)
			}
			if got.Issues[0] != (RecordIOIssue{Kind: tc.kind, Size: len(tc.data)}) {
				t.Fatalf("issue=%+v", got.Issues[0])
			}
		})
	}
}

func TestReadRecordIOTrailingBytesAreAccountedFor(t *testing.T) {
	valid := recordIOFrame(0, nil)
	got := ReadRecordIO(append(bytes.Clone(valid), []byte("junkRD")...))
	if len(got.Records) != 1 || len(got.Records[0].Payload) != 0 || got.Skipped != 4 || len(got.Issues) != 2 {
		t.Fatalf("trailing bytes=%+v", got)
	}
	if got.Issues[0] != (RecordIOIssue{Kind: RecordIOInvalidHeader, Offset: len(valid), Size: 4}) ||
		got.Issues[1] != (RecordIOIssue{Kind: RecordIOTruncatedHeader, Offset: len(valid) + 4, Size: 2, Expected: recordHeadSize}) {
		t.Fatalf("issues=%+v", got.Issues)
	}
	if got := ReadRecordIO(nil); len(got.Records) != 0 || got.Skipped != 0 || len(got.Issues) != 0 {
		t.Fatalf("empty message=%+v", got)
	}
}
