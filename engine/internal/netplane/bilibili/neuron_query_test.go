package bilibili_test

import (
	"encoding/binary"
	"testing"

	"dev.vilox/engine/internal/netplane/bilibili"
)

// Fixed checksums from the independent Python reference for the two golden
// event sizes below. Query tests do not reproduce the production CRC routine.
func neuronRecord(t *testing.T, payload []byte) []byte {
	t.Helper()
	word := uint32(len(payload))
	crc, exists := map[int]byte{40: 0x45, 61: 0xc8}[len(payload)]
	if !exists {
		t.Fatalf("missing reference checksum for golden size %d", len(payload))
	}
	frame := []byte{'R', 'D', 'I', 'O', 0, 0, 0, 0, crc}
	binary.BigEndian.PutUint32(frame[4:8], word)
	return append(frame, payload...)
}

func TestNeuronQueryUsesEventAndFieldSubsetAndKeepsDamage(t *testing.T) {
	decoder, _ := infocDecoder(t)
	frame := neuronRecord(t, appEventWire)
	data := append(append([]byte{}, frame...), frame...)
	result, err := decoder.QueryRecordIO(data, bilibili.NeuronQuery{EventID: "sample.click", ExtendedFields: map[string]string{"epid": "96852"}})
	if err != nil || result.Count != 2 || !result.Complete || result.Matches[1].Offset != len(frame) {
		t.Fatalf("query=%+v err=%v", result, err)
	}
	for _, fields := range []map[string]string{{"epid": "other"}, {"absent": ""}} {
		result, err := decoder.QueryRecordIO(data, bilibili.NeuronQuery{EventID: "sample.click", ExtendedFields: fields})
		if err != nil || result.Count != 0 || !result.Complete {
			t.Fatalf("mismatch=%+v err=%v", result, err)
		}
	}
	data = append(data, frame[:len(frame)-1]...)
	result, err = decoder.QueryRecordIO(data, bilibili.NeuronQuery{EventID: "sample.click"})
	if err != nil || result.Count != 2 || result.Complete || len(result.Issues) != 1 {
		t.Fatalf("damaged=%+v err=%v", result, err)
	}
	if _, err := decoder.QueryRecordIO(frame, bilibili.NeuronQuery{}); err == nil {
		t.Fatal("query without event ID accepted")
	}
}

func TestNeuronQueryMatchesIndividualBatchedExposures(t *testing.T) {
	decoder, schemas := infocDecoder(t)
	wire, err := schemas.FromJSON("infoc.AppEvent", []byte(`{"event_id":"batch","app_exposure_info":{"content_infos":[{"event_id":"item.show","extended_fields":{"epid":"96852"}},{"event_id":"item.show","extended_fields":{"epid":"2"}}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	result, err := decoder.QueryRecordIO(neuronRecord(t, wire), bilibili.NeuronQuery{EventID: "item.show", ExtendedFields: map[string]string{"epid": "96852"}})
	if err != nil || result.Count != 1 || !result.Complete || result.Matches[0].ContentIndex == nil || *result.Matches[0].ContentIndex != 0 {
		t.Fatalf("exposure=%+v err=%v", result, err)
	}
}
