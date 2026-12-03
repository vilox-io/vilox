package bilibili

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	jsonpatch "github.com/evanphx/json-patch/v5"
)

type CorrelationTarget struct {
	AdCB      string `json:"adCB"`
	RequestID string `json:"requestId"`
	Prefix    string `json:"prefix"`
}
type CorrelationInput struct {
	Body    json.RawMessage     `json:"body"`
	ID      string              `json:"correlationId,omitempty"`
	Targets []CorrelationTarget `json:"targets"`
}
type CorrelationResult struct {
	ID   string          `json:"correlationId"`
	Body json.RawMessage `json:"body"`
}

// InjectCorrelation replaces only explicit existing fields. Callers select the
// response shape; integer identifiers in the remaining payload stay lossless.
func InjectCorrelation(input CorrelationInput) (CorrelationResult, error) {
	if len(input.Targets) == 0 {
		return CorrelationResult{}, errors.New("BILIBILI_CORRELATION_TARGET_REQUIRED")
	}
	if input.ID == "" {
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return CorrelationResult{}, err
		}
		input.ID = hex.EncodeToString(id[:])
	}
	operations := []map[string]any{}
	for _, target := range input.Targets {
		if target.AdCB == "" || target.RequestID == "" || target.AdCB[0] != '/' || target.RequestID[0] != '/' || target.AdCB == target.RequestID {
			return CorrelationResult{}, errors.New("BILIBILI_CORRELATION_POINTER_INVALID")
		}
		operations = append(operations, map[string]any{"op": "replace", "path": target.AdCB, "value": input.ID}, map[string]any{"op": "replace", "path": target.RequestID, "value": target.Prefix + input.ID})
	}
	encoded, _ := json.Marshal(operations)
	patch, err := jsonpatch.DecodePatch(encoded)
	if err != nil {
		return CorrelationResult{}, err
	}
	body, err := patch.Apply(input.Body)
	if err != nil {
		return CorrelationResult{}, fmt.Errorf("BILIBILI_CORRELATION_TARGET_MISSING: %w", err)
	}
	return CorrelationResult{ID: input.ID, Body: body}, nil
}

type AdvertisingQuery struct {
	CorrelationID string                     `json:"correlationId"`
	Event         string                     `json:"event,omitempty"`
	Expected      map[string]json.RawMessage `json:"expected,omitempty"`
}
type AdvertisingMatches struct {
	Reports []json.RawMessage `json:"reports"`
	Count   int               `json:"count"`
}

func QueryAdvertising(report AdvertisingReport, query AdvertisingQuery) (AdvertisingMatches, error) {
	result := AdvertisingMatches{Reports: []json.RawMessage{}}
	if query.CorrelationID == "" {
		return result, errors.New("BILIBILI_AD_CORRELATION_REQUIRED")
	}
	for _, raw := range report.Reports {
		var value map[string]json.RawMessage
		if json.Unmarshal(raw, &value) != nil {
			return result, errors.New("BILIBILI_AD_REPORT_INVALID_JSON_OBJECT")
		}
		var id, event string
		if json.Unmarshal(value["ad_cb"], &id) != nil || id != query.CorrelationID {
			continue
		}
		if query.Event != "" && (json.Unmarshal(value["event"], &event) != nil || event != query.Event) {
			continue
		}
		matched := true
		for name, expected := range query.Expected {
			actual, exists := value[name]
			if !exists || !equalJSON(actual, expected) {
				matched = false
				break
			}
		}
		if matched {
			result.Reports = append(result.Reports, raw)
		}
	}
	result.Count = len(result.Reports)
	return result, nil
}
func equalJSON(a, b []byte) bool {
	var left, right any
	d := json.NewDecoder(bytes.NewReader(a))
	d.UseNumber()
	if d.Decode(&left) != nil {
		return false
	}
	d = json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if d.Decode(&right) != nil {
		return false
	}
	x, _ := json.Marshal(left)
	y, _ := json.Marshal(right)
	return bytes.Equal(x, y)
}
