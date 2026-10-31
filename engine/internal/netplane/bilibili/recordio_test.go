package bilibili

import (
	"os"
	"testing"
)

func TestReadRecordIOMatchesReferenceFixtures(t *testing.T) {
	simple, err := os.ReadFile("testdata/recordio_test.io")
	if err != nil {
		t.Fatal(err)
	}
	got := ReadRecordIO(simple)
	if len(got.Records) == 0 || got.Skipped != 0 {
		t.Fatalf("records=%d skipped=%d", len(got.Records), got.Skipped)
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
