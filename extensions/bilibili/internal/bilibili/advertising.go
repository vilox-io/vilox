package bilibili

import (
	"encoding/json"
	"errors"
	"net/url"
)

// AdvertisingKind is deliberately limited to endpoints established by the
// supplied gradation_air tests/ad/rules_store.py. No arbitrary monitoring URL
// is classified as an advertisement merely because it has query parameters.
func AdvertisingKind(host, path string) string {
	if host == "cm.bilibili.com" {
		switch path {
		case "/cm/api/fees/wise":
			return "billing"
		case "/cm/api/conversion/mobile/v1", "/cm/api/conversion/mobile/v2":
			return "ui"
		}
	}
	if host == "btp.bilibili.co" {
		switch path {
		case "/html/jump.html", "/html/click.html", "/html/show.html":
			return "monitor"
		}
	}
	return ""
}

type AdvertisingReport struct {
	Kind    string              `json:"reportKind"`
	Reports []json.RawMessage   `json:"reports,omitempty"`
	Payload json.RawMessage     `json:"payload,omitempty"`
	Query   map[string][]string `json:"query,omitempty"`
}

// DecodeAdvertising retains all uploads and the original JSON object. Legacy
// tests kept only uploads[0]; doing so in a details view would hide reports.
func DecodeAdvertising(kind, path string, body []byte, query url.Values) (AdvertisingReport, error) {
	result := AdvertisingReport{Kind: kind, Query: query}
	if kind == "monitor" {
		return result, nil
	}
	if kind != "billing" && kind != "ui" {
		return AdvertisingReport{}, errors.New("BILIBILI_AD_REPORT_UNSUPPORTED")
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(body, &object); err != nil || object == nil {
		return AdvertisingReport{}, errors.New("BILIBILI_AD_REPORT_INVALID_JSON_OBJECT")
	}
	result.Payload = json.RawMessage(body)
	if path == "/cm/api/conversion/mobile/v1" {
		result.Reports = []json.RawMessage{result.Payload}
		return result, nil
	}
	if raw, exists := object["uploads"]; !exists || json.Unmarshal(raw, &result.Reports) != nil || result.Reports == nil {
		return AdvertisingReport{}, errors.New("BILIBILI_AD_REPORT_UPLOADS_REQUIRED")
	}
	for _, report := range result.Reports {
		var upload map[string]json.RawMessage
		if err := json.Unmarshal(report, &upload); err != nil || upload == nil {
			return AdvertisingReport{}, errors.New("BILIBILI_AD_REPORT_UPLOAD_INVALID")
		}
	}
	return result, nil
}
