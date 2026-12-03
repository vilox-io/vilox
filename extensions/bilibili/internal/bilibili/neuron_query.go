package bilibili

import (
	"encoding/json"
	"errors"
)

type NeuronQuery struct {
	EventID        string            `json:"eventId"`
	ExtendedFields map[string]string `json:"extendedFields,omitempty"`
}

// NeuronMatch retains the complete original decoded event. ContentIndex is set
// only for an individual event inside an AppExposureInfo batch.
type NeuronMatch struct {
	Offset         int               `json:"offset"`
	EventID        string            `json:"eventId"`
	ExtendedFields map[string]string `json:"extendedFields,omitempty"`
	ContentIndex   *int              `json:"contentIndex,omitempty"`
	Event          json.RawMessage   `json:"event"`
}

type NeuronQueryResult struct {
	Matches  []NeuronMatch       `json:"matches"`
	Count    int                 `json:"count"`
	Complete bool                `json:"complete"`
	Skipped  int                 `json:"skipped"`
	Issues   []RecordIOIssue     `json:"issues,omitempty"`
	Errors   []NeuronDecodeError `json:"errors,omitempty"`
}

// QueryRecordIO filters decoded events by event ID and a string-map subset.
// A matching event in a damaged upload does not imply complete capture: framing
// and protobuf failures remain attached to the query result.
func (d *NeuronDecoder) QueryRecordIO(data []byte, query NeuronQuery) (NeuronQueryResult, error) {
	if query.EventID == "" {
		return NeuronQueryResult{}, errors.New("NEURON_EVENT_ID_REQUIRED")
	}
	decoded := d.DecodeRecordIO(data)
	result := NeuronQueryResult{
		Matches: []NeuronMatch{}, Complete: len(decoded.Issues) == 0 && len(decoded.Errors) == 0,
		Skipped: decoded.Skipped, Issues: decoded.Issues, Errors: decoded.Errors,
	}
	for _, event := range decoded.Events {
		var value struct {
			EventID        string            `json:"event_id"`
			ExtendedFields map[string]string `json:"extended_fields"`
			Exposure       struct {
				ContentInfos []struct {
					EventID        string            `json:"event_id"`
					ExtendedFields map[string]string `json:"extended_fields"`
				} `json:"content_infos"`
			} `json:"app_exposure_info"`
		}
		if err := json.Unmarshal(event.Event, &value); err != nil {
			return NeuronQueryResult{}, err
		}
		if neuronMatches(query, value.EventID, value.ExtendedFields) {
			result.Matches = append(result.Matches, NeuronMatch{Offset: event.Offset, EventID: value.EventID, ExtendedFields: value.ExtendedFields, Event: event.Event})
		}
		for i, content := range value.Exposure.ContentInfos {
			if neuronMatches(query, content.EventID, content.ExtendedFields) {
				result.Matches = append(result.Matches, NeuronMatch{Offset: event.Offset, EventID: content.EventID, ExtendedFields: content.ExtendedFields, ContentIndex: &i, Event: event.Event})
			}
		}
	}
	result.Count = len(result.Matches)
	return result, nil
}

func neuronMatches(query NeuronQuery, eventID string, fields map[string]string) bool {
	if eventID != query.EventID {
		return false
	}
	for key, value := range query.ExtendedFields {
		if actual, exists := fields[key]; !exists || actual != value {
			return false
		}
	}
	return true
}
