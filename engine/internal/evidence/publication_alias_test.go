package evidence

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

func TestPublicationBufferAliasesKeepMetadataAndIndependentInputsCharged(t *testing.T) {
	body := []byte("original immutable body")
	copyBody := bytes.Clone(body)
	for _, test := range []struct {
		name         string
		bodies       [][]byte
		payloadBytes int64
		driverBytes  int64
	}{
		{"same-span", [][]byte{body, body}, int64(2 * len(body)), int64(len(body))},
		{"equal-copy", [][]byte{body, copyBody}, int64(4 * len(body)), int64(len(body))},
		{"same-start-different-length", [][]byte{body, body[:len(body)-1]}, int64(2 * (2*len(body) - 1)), int64(len(body))},
		{"same-allocation-different-start", [][]byte{body, body[1:]}, int64(2 * (2*len(body) - 1)), int64(len(body))},
		{"empty", [][]byte{nil, {}, body[:0]}, 0, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			writes := make([]publicationWrite, len(test.bodies))
			for i, body := range test.bodies {
				writes[i] = publicationWrite{StageWrite: StageWrite{Kind: "author_note", Body: body}}
			}
			budget, err := publicationBudget(writes)
			want := test.payloadBytes + test.driverBytes + int64(len(writes))*(64<<10)
			if err != nil || budget != want {
				t.Fatal("payload alias lost metadata, driver, or distinct input charge", budget, want, err)
			}
		})
	}
}

func TestPublicationMaximumAliasedBodyKeepsDistinctEvidenceKindsAndReceipts(t *testing.T) {
	ev, _ := evidenceFixture(t)
	body := bytes.Repeat([]byte("m"), contracts.MaxCapturedBodyBytes)
	items, release, err := ev.PutStagePinned(context.Background(), "w", []StageWrite{{Kind: "response_body", Body: body}, {Kind: "delivered_response_body", Body: body}}, nil)
	if err != nil {
		t.Fatal("one maximum borrowed payload cannot publish its two semantic identities", err)
	}
	defer release()
	if len(items) != 2 || items[0].EvidenceID == items[1].EvidenceID || items[0].Kind != "response_body" || items[1].Kind != "delivered_response_body" || items[0].Hash != items[1].Hash {
		t.Fatal("aliased payload collapsed evidence identities", items)
	}
	for _, item := range items {
		actual, saved, unpin, err := ev.ReadOwned(context.Background(), item.EvidenceID, "w")
		if err != nil {
			t.Fatal(err)
		}
		if saved.Kind != item.Kind || !bytes.Equal(actual, body) {
			unpin()
			t.Fatal("semantic evidence did not retain original bytes", saved)
		}
		unpin()
	}
	var objects int
	if err := ev.DB.DB.QueryRowContext(context.Background(), "SELECT count(*) FROM evidence_objects WHERE hash=?", items[0].Hash).Scan(&objects); err != nil || objects != 1 {
		t.Fatal("immutable BLOB sharing changed", objects, err)
	}
	independent := bytes.Clone(body)
	if _, release, err := ev.PutStagePinned(context.Background(), "w", []StageWrite{{Kind: "response_body", Body: body}, {Kind: "delivered_response_body", Body: independent}}, nil); !errors.Is(err, ErrPublicationCapacity) || release != nil {
		t.Fatal("independently allocated equal content bypassed original memory bound", err)
	}
	rows, err := ev.DB.List(context.Background(), "evidence", "w")
	if err != nil || len(rows) != 2 {
		t.Fatal("rejected copied stage published extra identities", len(rows), err)
	}
}
