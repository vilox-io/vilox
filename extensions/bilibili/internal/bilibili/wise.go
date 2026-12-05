package bilibili

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"runtime"
	"sort"
	"strings"

	"dev.vilox/engine/extensions/bilibili/internal/netplane"
)

// WiseKind describes one original Popular case family. Events is empty for the
// UI-only vv/vt case, which carries no Wise field oracle.
type WiseKind struct {
	Kind   string   `json:"kind"`
	Events []string `json:"events"`
}

// WiseKinds reproduces the exact original Popular case-family mapping that
// oracle.py consumed through generate.KINDS. It is migration metadata, not a
// classifier: no other endpoint or App family is inferred from it.
var WiseKinds = map[string]WiseKind{
	"test_热门cpt曝光上报":   {Kind: "show", Events: []string{"show"}},
	"test_热门cpt严格曝光上报": {Kind: "strict_show", Events: []string{"strict_show"}},
	"test_热门cpt库存上报":   {Kind: "inventory", Events: []string{"show", "strict_show"}},
	"test_热门cpt点击上报":   {Kind: "click", Events: []string{"click"}},
	"test_热门cpt关闭上报":   {Kind: "close", Events: []string{"close"}},
	"test_热门vv改vt":     {Kind: "vv_vt", Events: []string{}},
}

const wiseInventorySourceID = 5321

// WiseAuditInput carries one sealed closed recording window plus the caller's
// explicit expectations. The audit never fetches traffic, resolves the plan,
// or reads the original migration bytes; those remain caller obligations.
type WiseAuditInput struct {
	Captured       json.RawMessage              `json:"captured"`
	Case           string                       `json:"case"`
	AdCB           string                       `json:"adCb"`
	SourceID       *int64                       `json:"sourceId"`
	Events         []string                     `json:"events"`
	Expectations   map[string]json.RawMessage   `json:"expectations"`
	CaptureSHA256  string                       `json:"captureSha256,omitempty"`
	CaptureWindows []WiseCaptureWindowReference `json:"captureWindows,omitempty"`
}

// WiseCaptureWindowReference identifies one sealed recording window the bytes
// in Captured are allowed to cover. Empty means the window is not independently
// pinned and the audit trusts the caller's boundary without re-deriving it.
type WiseCaptureWindowReference struct {
	RecordingID string `json:"recordingId"`
	AfterSeq    int64  `json:"afterSeq"`
	ThroughSeq  int64  `json:"throughSeq"`
}

type wiseCapturedFlow struct {
	FlowID          string `json:"flowId"`
	URL             string `json:"url"`
	RequestComplete bool   `json:"requestComplete"`
}

type wiseCapturedRequest struct {
	Flow         wiseCapturedFlow    `json:"flow"`
	Headers      map[string][]string `json:"headers"`
	BodyBase64   string              `json:"bodyBase64"`
	EvidenceRefs []string            `json:"evidenceRefs"`
}

type wiseCapturedWindow struct {
	Complete   bool                  `json:"complete"`
	Count      int                   `json:"count"`
	Window     map[string]any        `json:"window"`
	Requests   []wiseCapturedRequest `json:"requests"`
	RawCapture json.RawMessage       `json:"-"`
}

// WiseFieldComparison is one original scalar field checked by string equality
// after lossless scalar normalization, mirroring the original Python
// json.loads/str comparison without executing legacy helper code.
type WiseFieldComparison struct {
	Field                 string `json:"field"`
	Present               bool   `json:"present"`
	ExpectedString        string `json:"expectedString"`
	ActualString          string `json:"actualString"`
	ValueType             string `json:"valueType"`
	Matches               bool   `json:"matches"`
	RawJSONToken          string `json:"rawJsonToken,omitempty"`
	UnsafeInteger         bool   `json:"unsafeInteger"`
	OriginalStringMatches bool   `json:"originalStringMatches"`
}

// WiseMatchingReport is one filtered upload plus every declared field verdict.
type WiseMatchingReport struct {
	FlowID                    string                `json:"flowId"`
	UploadIndex               int                   `json:"uploadIndex"`
	Event                     string                `json:"event"`
	RawBodySHA256             string                `json:"rawBodySha256"`
	DecodedBodySHA256         string                `json:"decodedBodySha256"`
	ContentEncoding           string                `json:"contentEncoding"`
	EvidenceRefs              []string              `json:"evidenceRefs"`
	FieldComparisons          []WiseFieldComparison `json:"fieldComparisons"`
	OriginalFieldSubsetPasses bool                  `json:"originalFieldSubsetMatches"`
}

// WiseBusinessCheck is one explicit pass/fail line consumed by a reviewer.
type WiseBusinessCheck struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	FlowID      string `json:"flowId,omitempty"`
	UploadIndex *int   `json:"uploadIndex,omitempty"`
	Expected    string `json:"expected"`
	Actual      string `json:"actual"`
	Passed      bool   `json:"passed"`
}

// WiseAuditResult is the complete audit document for one sealed window.
type WiseAuditResult struct {
	Format                                  string               `json:"format"`
	Case                                    string               `json:"case"`
	Kind                                    string               `json:"kind"`
	Expected                                map[string]any       `json:"expected"`
	Counts                                  map[string]int       `json:"counts"`
	AllUploadsInspected                     int                  `json:"allUploadsInspected"`
	MatchingReports                         []WiseMatchingReport `json:"matchingReports"`
	NumberTokens                            []map[string]any     `json:"numberTokens"`
	OriginalAssertionsSatisfiedInThisWindow bool                 `json:"originalAssertionsSatisfiedInThisWindow"`
	BusinessChecks                          []WiseBusinessCheck  `json:"businessChecks"`
	RuntimeBusinessAccepted                 bool                 `json:"runtimeBusinessAccepted"`
	GoRuntime                               string               `json:"goRuntime"`
	Capture                                 map[string]any       `json:"capture"`
	Notes                                   []string             `json:"notes"`
}

func sha256Hex(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// AuditWise reproduces oracle.py's byte-level field audit. Numbers decode
// through json.Decoder.UseNumber and canonicalize with full precision, so a
// 64-bit advertising identifier survives instead of collapsing through a
// float64 the way the JS decoder does.
func AuditWise(input WiseAuditInput) (WiseAuditResult, error) {
	kind, exists := WiseKinds[input.Case]
	if !exists {
		return WiseAuditResult{}, errors.New("WISE_AUDIT_UNKNOWN_ORIGINAL_CASE")
	}
	if !sameStringSet(kind.Events, input.Events) {
		return WiseAuditResult{}, errors.New("WISE_AUDIT_EVENT_FILTER_CHANGED")
	}
	expectedAdCB := input.AdCB
	if kind.Kind == "inventory" {
		if expectedAdCB != "" {
			return WiseAuditResult{}, errors.New("WISE_AUDIT_INVENTORY_AD_CB_REQUIRED_EMPTY")
		}
		if input.SourceID == nil || *input.SourceID != wiseInventorySourceID {
			return WiseAuditResult{}, errors.New("WISE_AUDIT_INVENTORY_SOURCE_ID_CHANGED")
		}
	}
	if len(input.Events) == 0 || len(input.Expectations) == 0 {
		return WiseAuditResult{}, errors.New("WISE_AUDIT_THIS_CASE_USES_ORIGINAL_UI_ORACLE_NOT_WISE_FIELDS")
	}
	captured, err := parseCaptured(input.Captured)
	if err != nil {
		return WiseAuditResult{}, err
	}
	if input.CaptureSHA256 != "" && !strings.EqualFold(input.CaptureSHA256, sha256Hex(captured.RawCapture)) {
		return WiseAuditResult{}, errors.New("WISE_AUDIT_CAPTURE_BYTES_CHANGED")
	}
	if err := pinCaptureWindows(captured.Window, input.CaptureWindows); err != nil {
		return WiseAuditResult{}, err
	}
	return auditCaptured(input, captured, kind)
}

func parseCaptured(raw json.RawMessage) (wiseCapturedWindow, error) {
	var captured wiseCapturedWindow
	captured.RawCapture = raw
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&captured); err != nil {
		return captured, fmt.Errorf("WISE_AUDIT_CAPTURE_INVALID: %w", err)
	}
	if !captured.Complete {
		return captured, errors.New("WISE_AUDIT_SEALED_COMPLETE_RECORDING_RESULT_REQUIRED")
	}
	recordingID, _ := captured.Window["recordingId"].(string)
	if recordingID == "" || len(captured.Window) == 0 {
		return captured, errors.New("WISE_AUDIT_SEALED_COMPLETE_RECORDING_RESULT_REQUIRED")
	}
	if captured.Count != len(captured.Requests) {
		return captured, errors.New("WISE_AUDIT_CAPTURE_COUNT_MISMATCH")
	}
	return captured, nil
}

func pinCaptureWindows(window map[string]any, references []WiseCaptureWindowReference) error {
	if len(references) == 0 {
		return nil
	}
	recordingID, _ := window["recordingId"].(string)
	for _, reference := range references {
		if reference.RecordingID == recordingID {
			return nil
		}
	}
	return errors.New("WISE_AUDIT_CAPTURE_RECORDING_ID_MISMATCH")
}

func auditCaptured(input WiseAuditInput, captured wiseCapturedWindow, kind WiseKind) (WiseAuditResult, error) {
	flowIDs := map[string]bool{}
	allUploads := 0
	reports := []WiseMatchingReport{}
	numberRows := []map[string]any{}
	for _, request := range captured.Requests {
		parsed, err := url.Parse(request.Flow.URL)
		if err != nil || parsed.Hostname() != "cm.bilibili.com" || parsed.Path != "/cm/api/fees/wise" {
			return WiseAuditResult{}, errors.New("WISE_AUDIT_ORIGINAL_WISE_ENDPOINT_REQUIRED")
		}
		if request.Flow.FlowID == "" || flowIDs[request.Flow.FlowID] || !request.Flow.RequestComplete {
			return WiseAuditResult{}, errors.New("WISE_AUDIT_UNIQUE_COMPLETE_REQUEST_REQUIRED")
		}
		if len(request.EvidenceRefs) == 0 {
			return WiseAuditResult{}, errors.New("WISE_AUDIT_FLOW_EVIDENCE_REQUIRED")
		}
		flowIDs[request.Flow.FlowID] = true
		raw, err := base64.StdEncoding.DecodeString(request.BodyBase64)
		if err != nil {
			return WiseAuditResult{}, fmt.Errorf("WISE_AUDIT_BODY_BASE64_INVALID: %w", err)
		}
		encoding, err := singleContentEncoding(request.Headers)
		if err != nil {
			return WiseAuditResult{}, err
		}
		body, err := netplane.DecodeHTTPContent(raw, encoding)
		if err != nil {
			return WiseAuditResult{}, fmt.Errorf("WISE_AUDIT_UNSUPPORTED_CONTENT_ENCODING: %w", err)
		}
		if encoding == "" {
			encoding = "identity"
		}
		var lexical map[string]json.RawMessage
		if err := json.Unmarshal(body, &lexical); err != nil || lexical == nil {
			return WiseAuditResult{}, errors.New("WISE_AUDIT_WISE_UPLOADS_REQUIRED")
		}
		var uploadsRaw []json.RawMessage
		if err := json.Unmarshal(lexical["uploads"], &uploadsRaw); err != nil || uploadsRaw == nil {
			return WiseAuditResult{}, errors.New("WISE_AUDIT_WISE_UPLOADS_REQUIRED")
		}
		for index, uploadRaw := range uploadsRaw {
			var upload map[string]json.RawMessage
			if err := json.Unmarshal(uploadRaw, &upload); err != nil || upload == nil {
				return WiseAuditResult{}, errors.New("WISE_AUDIT_WISE_UPLOAD_OBJECT_REQUIRED")
			}
			allUploads++
			if !matchesFilter(upload, input, kind) {
				continue
			}
			report, rows, err := compareUpload(request, upload, input.Expectations, index, raw, body, encoding)
			if err != nil {
				return WiseAuditResult{}, err
			}
			reports = append(reports, report)
			numberRows = append(numberRows, rows...)
		}
	}
	return assembleResult(input, captured, kind, reports, numberRows, allUploads), nil
}

func singleContentEncoding(headers map[string][]string) (string, error) {
	encodings := []string{}
	for name, values := range headers {
		if strings.EqualFold(name, "content-encoding") {
			encodings = append(encodings, values...)
		}
	}
	if len(encodings) > 1 {
		return "", errors.New("WISE_AUDIT_COMPOUND_ENCODING_REQUIRES_EXPLICIT_REVIEW")
	}
	if len(encodings) == 0 {
		return "", nil
	}
	return strings.ToLower(strings.TrimSpace(encodings[0])), nil
}

func matchesFilter(upload map[string]json.RawMessage, input WiseAuditInput, kind WiseKind) bool {
	var adCB, event string
	if json.Unmarshal(upload["ad_cb"], &adCB) != nil || adCB != input.AdCB {
		return false
	}
	if input.SourceID != nil {
		number, err := scalarNumber(upload["src_id"])
		if err != nil || number != fmt.Sprint(*input.SourceID) {
			return false
		}
	}
	if json.Unmarshal(upload["event"], &event) != nil {
		return false
	}
	for _, allowed := range input.Events {
		if event == allowed {
			return true
		}
	}
	return false
}

func compareUpload(request wiseCapturedRequest, upload map[string]json.RawMessage, expectations map[string]json.RawMessage, index int, raw, body []byte, encoding string) (WiseMatchingReport, []map[string]any, error) {
	fields := make([]string, 0, len(expectations))
	for field := range expectations {
		fields = append(fields, field)
	}
	sort.Strings(fields)
	event := ""
	if decoded, err := scalarString(upload["event"]); err == nil {
		event = decoded
	}
	report := WiseMatchingReport{
		FlowID: request.Flow.FlowID, UploadIndex: index, Event: event,
		RawBodySHA256: sha256Hex(raw), DecodedBodySHA256: sha256Hex(body),
		ContentEncoding: encoding, EvidenceRefs: request.EvidenceRefs,
		FieldComparisons: []WiseFieldComparison{}, OriginalFieldSubsetPasses: true,
	}
	numberRows := []map[string]any{}
	for _, field := range fields {
		comparison := WiseFieldComparison{Field: field}
		expectedToken, err := canonicalScalarToken(expectations[field])
		if err != nil {
			return report, nil, fmt.Errorf("WISE_AUDIT_EXPECTATION_NOT_SCALAR: %s", field)
		}
		comparison.ExpectedString = expectedToken
		actualRaw, present := upload[field]
		comparison.Present = present
		if present {
			actualToken, err := canonicalScalarToken(actualRaw)
			if err != nil {
				return report, nil, fmt.Errorf("WISE_AUDIT_ACTUAL_NOT_SCALAR: %s", field)
			}
			comparison.ActualString = actualToken
			comparison.ValueType = scalarType(actualRaw)
			comparison.RawJSONToken = string(bytes.TrimSpace(actualRaw))
			comparison.UnsafeInteger = unsafeInteger(actualRaw)
			comparison.OriginalStringMatches = actualToken == expectedToken
			comparison.Matches = comparison.OriginalStringMatches
			if isJSONNumber(actualRaw) {
				numberRows = append(numberRows, map[string]any{
					"flowId": request.Flow.FlowID, "uploadIndex": index, "field": field,
					"rawJsonToken": comparison.RawJSONToken, "actualString": actualToken,
					"unsafeInteger": comparison.UnsafeInteger,
				})
			}
		} else {
			comparison.ActualString = "<absent>"
			comparison.ValueType = "absent"
			comparison.Matches = false
		}
		report.FieldComparisons = append(report.FieldComparisons, comparison)
		if !comparison.Matches {
			report.OriginalFieldSubsetPasses = false
		}
	}
	return report, numberRows, nil
}

func assembleResult(input WiseAuditInput, captured wiseCapturedWindow, kind WiseKind, reports []WiseMatchingReport, numberRows []map[string]any, allUploads int) WiseAuditResult {
	counts := map[string]int{}
	for _, event := range input.Events {
		counts[event] = 0
	}
	for _, report := range reports {
		counts[report.Event]++
	}
	satisfied := true
	for _, count := range counts {
		if count != 1 {
			satisfied = false
		}
	}
	for _, report := range reports {
		if !report.OriginalFieldSubsetPasses {
			satisfied = false
		}
	}
	checks := []WiseBusinessCheck{}
	for _, event := range input.Events {
		checks = append(checks, WiseBusinessCheck{
			ID: "original_" + event + "_exact_one", Kind: "raw-wise-count",
			Expected: "1", Actual: fmt.Sprint(counts[event]), Passed: counts[event] == 1,
		})
	}
	for _, report := range reports {
		for _, comparison := range report.FieldComparisons {
			index := report.UploadIndex
			checks = append(checks, WiseBusinessCheck{
				ID: "original_" + report.Event + "_" + comparison.Field, Kind: "raw-wise-string-subset",
				FlowID: report.FlowID, UploadIndex: &index,
				Expected: comparison.ExpectedString, Actual: comparison.ActualString, Passed: comparison.Matches,
			})
		}
	}
	return WiseAuditResult{
		Format: "vilox.original-popular-wise-numeric-audit/v1",
		Case:   input.Case, Kind: kind.Kind,
		Expected: map[string]any{
			"fields": rawMessageMap(input.Expectations), "adCb": input.AdCB,
			"sourceId": input.SourceID, "events": input.Events,
		},
		Counts: counts, AllUploadsInspected: allUploads,
		MatchingReports: reports, NumberTokens: numberRows,
		OriginalAssertionsSatisfiedInThisWindow: satisfied,
		BusinessChecks:                          checks,
		RuntimeBusinessAccepted:                 false,
		GoRuntime:                               runtime.Version(),
		Capture: map[string]any{
			"sha256": sha256Hex(captured.RawCapture), "window": captured.Window, "complete": true,
		},
		Notes: []string{
			"Uses lossless UseNumber scalar normalization and string equality to reproduce the original helper comparison; it never imports or executes old pytest/helper code.",
			"All uploads are retained instead of silently dropping uploads after index zero.",
			"The input closed recording boundary requires separate parent review; no inference is made outside it.",
			"Numeric audit cannot turn a partial or absent capture into business acceptance.",
		},
	}
}

func rawMessageMap(values map[string]json.RawMessage) map[string]json.RawMessage {
	result := make(map[string]json.RawMessage, len(values))
	for key, value := range values {
		result[key] = value
	}
	return result
}

func sameStringSet(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	counts := map[string]int{}
	for _, value := range left {
		counts[value]++
	}
	for _, value := range right {
		counts[value]--
		if counts[value] < 0 {
			return false
		}
	}
	return true
}

// canonicalScalarToken decodes one JSON scalar losslessly and returns the exact
// string the original Python str() comparison used. Numbers normalize through
// big.Rat so 1e2, 100 and 100.0 collapse to one canonical integer/decimal text,
// while full precision is retained for unsafe 64-bit identifiers.
func canonicalScalarToken(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", errors.New("empty")
	}
	switch trimmed[0] {
	case '"':
		var value string
		if err := json.Unmarshal(trimmed, &value); err != nil {
			return "", err
		}
		return value, nil
	case 't', 'f':
		var value bool
		if err := json.Unmarshal(trimmed, &value); err != nil {
			return "", err
		}
		if value {
			return "true", nil
		}
		return "false", nil
	case 'n':
		return "<null>", nil
	}
	if !isJSONNumber(trimmed) {
		return "", errors.New("not a scalar")
	}
	rational, ok := new(big.Rat).SetString(string(trimmed))
	if !ok {
		return "", errors.New("invalid number")
	}
	if rational.IsInt() {
		return rational.Num().String(), nil
	}
	return rational.RatString(), nil
}

func scalarNumber(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if !isJSONNumber(trimmed) {
		return "", errors.New("not a number")
	}
	rational, ok := new(big.Rat).SetString(string(trimmed))
	if !ok {
		return "", errors.New("invalid number")
	}
	if rational.IsInt() {
		return rational.Num().String(), nil
	}
	return rational.RatString(), nil
}

func scalarString(raw json.RawMessage) (string, error) {
	var value string
	if err := json.Unmarshal(bytes.TrimSpace(raw), &value); err != nil {
		return "", err
	}
	return value, nil
}

func isJSONNumber(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false
	}
	first := trimmed[0]
	return first == '-' || first >= '0' && first <= '9'
}

func scalarType(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "invalid"
	}
	switch trimmed[0] {
	case '"':
		return "string"
	case 't', 'f':
		return "boolean"
	case 'n':
		return "null"
	}
	if isJSONNumber(trimmed) {
		return "number"
	}
	return "object"
}

func unsafeInteger(raw json.RawMessage) bool {
	if !isJSONNumber(raw) {
		return false
	}
	rational, ok := new(big.Rat).SetString(string(bytes.TrimSpace(raw)))
	if !ok || !rational.IsInt() {
		return false
	}
	limit := big.NewInt(9007199254740991)
	absolute := new(big.Int).Abs(rational.Num())
	return absolute.Cmp(limit) > 0
}
