// Command junit converts the controlled Vilox run report view into JUnit XML.
//
// It reads one versioned RunReport JSON object from standard input and writes
// one JUnit XML document to standard output. It does not open run directories,
// evidence files, or network connections.
package main

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/vilox-io/vilox/sdk/types"
)

const (
	reportVersion = 1
	// The CLI writes the RPC result with a trailing newline.
	inputLimit = int64(types.RPCResponseBytes) + 1

	codeInputInvalid       = "REPORT_INPUT_INVALID"
	codeVersionUnsupported = "REPORT_VERSION_UNSUPPORTED"
	codeOutputFailed       = "REPORT_OUTPUT_FAILED"
)

type consumerError struct {
	code   string
	detail string
}

func (e *consumerError) Error() string {
	return e.code + ": " + e.detail
}

func fail(code, format string, args ...any) error {
	return &consumerError{code: code, detail: fmt.Sprintf(format, args...)}
}

func main() {
	if err := run(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "vilox-junit:", err)
		os.Exit(1)
	}
}

func run(input io.Reader, output io.Writer) error {
	report, err := readReport(input)
	if err != nil {
		return err
	}
	document := convert(report)
	body, err := xml.MarshalIndent(document, "", "  ")
	if err != nil {
		return fail(codeOutputFailed, "encode JUnit XML: %v", err)
	}
	payload := make([]byte, 0, len(xml.Header)+len(body)+1)
	payload = append(payload, xml.Header...)
	payload = append(payload, body...)
	payload = append(payload, '\n')
	written, err := output.Write(payload)
	if err != nil {
		return fail(codeOutputFailed, "write JUnit XML: %v", err)
	}
	if written != len(payload) {
		return fail(codeOutputFailed, "write JUnit XML: short write (%d of %d bytes)", written, len(payload))
	}
	return nil
}

func readReport(input io.Reader) (types.RunReport, error) {
	data, err := io.ReadAll(io.LimitReader(input, inputLimit+1))
	if err != nil {
		return types.RunReport{}, fail(codeInputInvalid, "read standard input: %v", err)
	}
	if int64(len(data)) > inputLimit {
		return types.RunReport{}, fail(codeInputInvalid, "input exceeds %d bytes", inputLimit)
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return types.RunReport{}, fail(codeInputInvalid, "input is empty")
	}
	if trimmed[0] != '{' {
		return types.RunReport{}, fail(codeInputInvalid, "input must be one JSON object")
	}
	if err := rejectNulls(trimmed); err != nil {
		return types.RunReport{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	var report types.RunReport
	if err := decoder.Decode(&report); err != nil {
		return types.RunReport{}, fail(codeInputInvalid, "decode report: %v", err)
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return types.RunReport{}, fail(codeInputInvalid, "input must contain exactly one JSON object")
	}
	if err := validateRequiredNumbers(trimmed); err != nil {
		return types.RunReport{}, err
	}
	if err := validateReport(report); err != nil {
		return types.RunReport{}, err
	}
	return report, nil
}

func validateRequiredNumbers(data []byte) error {
	var presence struct {
		Cells []struct {
			DurationMs *int64 `json:"durationMs"`
			Attempts   []struct {
				Attempt    *int64 `json:"attempt"`
				DurationMs *int64 `json:"durationMs"`
			} `json:"attempts"`
		} `json:"cells"`
	}
	if err := json.Unmarshal(data, &presence); err != nil {
		return fail(codeInputInvalid, "decode report: %v", err)
	}
	for cellIndex, cell := range presence.Cells {
		where := fmt.Sprintf("cells[%d]", cellIndex)
		if cell.DurationMs == nil {
			return fail(codeInputInvalid, "%s.durationMs is required", where)
		}
		for attemptIndex, attempt := range cell.Attempts {
			attemptWhere := fmt.Sprintf("%s.attempts[%d]", where, attemptIndex)
			if attempt.Attempt == nil {
				return fail(codeInputInvalid, "%s.attempt is required", attemptWhere)
			}
			if attempt.DurationMs == nil {
				return fail(codeInputInvalid, "%s.durationMs is required", attemptWhere)
			}
		}
	}
	return nil
}

func rejectNulls(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fail(codeInputInvalid, "decode report: %v", err)
		}
		if token == nil {
			return fail(codeInputInvalid, "null is not allowed in a report")
		}
	}
}

func validateReport(report types.RunReport) error {
	if report.Version != reportVersion {
		return fail(codeVersionUnsupported, "unsupported report version %d (expected %d)", report.Version, reportVersion)
	}
	if report.RunID == "" {
		return fail(codeInputInvalid, "runId must not be empty")
	}
	if report.Cells == nil {
		return fail(codeInputInvalid, "cells must be an array")
	}
	for index, cell := range report.Cells {
		if err := validateCell(index, cell); err != nil {
			return err
		}
	}
	return nil
}

func validateCell(index int, cell types.ReportCell) error {
	where := fmt.Sprintf("cells[%d]", index)
	if cell.CaseID == "" {
		return fail(codeInputInvalid, "%s.caseId must not be empty", where)
	}
	if cell.DeviceID == "" {
		return fail(codeInputInvalid, "%s.deviceId must not be empty", where)
	}
	if !terminalStatus(cell.Status) {
		return fail(codeInputInvalid, "%s.status %q is not a terminal Vilox status", where, cell.Status)
	}
	if cell.DurationMs < 0 {
		return fail(codeInputInvalid, "%s.durationMs must not be negative", where)
	}
	if cell.Attempts == nil {
		return fail(codeInputInvalid, "%s.attempts must be an array", where)
	}
	for attemptIndex, attempt := range cell.Attempts {
		attemptWhere := fmt.Sprintf("%s.attempts[%d]", where, attemptIndex)
		if attempt.Attempt < 0 {
			return fail(codeInputInvalid, "%s.attempt must not be negative", attemptWhere)
		}
		if !terminalStatus(attempt.Status) {
			return fail(codeInputInvalid, "%s.status %q is not a terminal Vilox status", attemptWhere, attempt.Status)
		}
		if attempt.DurationMs < 0 {
			return fail(codeInputInvalid, "%s.durationMs must not be negative", attemptWhere)
		}
		if attempt.Evidence == nil {
			return fail(codeInputInvalid, "%s.evidence must be an array", attemptWhere)
		}
		for _, gap := range attempt.EvidenceGaps {
			if gap.Step < 1 || gap.Code == "" || gap.Missing == nil {
				return fail(codeInputInvalid, "%s.evidenceGaps requires a step, code and array of missing artifacts", attemptWhere)
			}
			for _, kind := range gap.Missing {
				if kind != "screenshot" && kind != "tree" && kind != "referenceImage" {
					return fail(codeInputInvalid, "%s.evidenceGaps contains an unknown artifact kind", attemptWhere)
				}
			}
		}
	}
	return nil
}

func terminalStatus(status string) bool {
	switch status {
	case "passed", "failed", "unstable", "blocked", "interrupted", "unverified", "skipped", "cancelled":
		return true
	}
	return false
}

type xmlTestSuites struct {
	XMLName  xml.Name       `xml:"testsuites"`
	Name     string         `xml:"name,attr"`
	Tests    int            `xml:"tests,attr"`
	Failures int            `xml:"failures,attr"`
	Errors   int            `xml:"errors,attr"`
	Skipped  int            `xml:"skipped,attr"`
	Time     string         `xml:"time,attr"`
	Suites   []xmlTestSuite `xml:"testsuite"`
}

type xmlTestSuite struct {
	Name       string        `xml:"name,attr"`
	Tests      int           `xml:"tests,attr"`
	Failures   int           `xml:"failures,attr"`
	Errors     int           `xml:"errors,attr"`
	Skipped    int           `xml:"skipped,attr"`
	Time       string        `xml:"time,attr"`
	Properties xmlProperties `xml:"properties"`
	Cases      []xmlTestCase `xml:"testcase"`
}

type xmlProperties struct {
	Items []xmlProperty `xml:"property"`
}

type xmlProperty struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
}

type xmlTestCase struct {
	Name       string         `xml:"name,attr"`
	ClassName  string         `xml:"classname,attr"`
	Time       string         `xml:"time,attr"`
	Status     string         `xml:"status,attr"`
	Attempts   int            `xml:"attempts,attr"`
	Failure    *xmlOutcome    `xml:"failure,omitempty"`
	Error      *xmlOutcome    `xml:"error,omitempty"`
	Skipped    *xmlOutcome    `xml:"skipped,omitempty"`
	Properties *xmlProperties `xml:"properties,omitempty"`
}

type xmlOutcome struct {
	Type    string `xml:"type,attr,omitempty"`
	Message string `xml:"message,attr"`
	Text    string `xml:",chardata"`
}

func convert(report types.RunReport) xmlTestSuites {
	suite := xmlTestSuite{
		Name: report.RunID,
		Properties: xmlProperties{Items: []xmlProperty{
			{Name: "runId", Value: report.RunID},
		}},
	}
	if report.SourceRunID != "" {
		suite.Properties.Items = append(suite.Properties.Items, xmlProperty{Name: "sourceRunId", Value: report.SourceRunID})
	}
	totalDurationMs := int64(0)
	for _, cell := range report.Cells {
		testCase, primary := buildTestCase(report, cell)
		suite.Cases = append(suite.Cases, testCase)
		switch primary {
		case "error":
			suite.Errors++
		case "failure":
			suite.Failures++
		case "skipped":
			suite.Skipped++
		}
		totalDurationMs += cell.DurationMs
	}
	suite.Tests = len(report.Cells)
	suite.Time = seconds(totalDurationMs)
	return xmlTestSuites{
		Name:     "vilox",
		Tests:    suite.Tests,
		Failures: suite.Failures,
		Errors:   suite.Errors,
		Skipped:  suite.Skipped,
		Time:     suite.Time,
		Suites:   []xmlTestSuite{suite},
	}
}

func buildTestCase(report types.RunReport, cell types.ReportCell) (xmlTestCase, string) {
	primary, outcomeType := classify(cell)
	testCase := xmlTestCase{
		Name:       displayName(cell),
		ClassName:  className(cell),
		Time:       seconds(cell.DurationMs),
		Status:     cell.Status,
		Attempts:   len(cell.Attempts),
		Properties: buildCellProperties(cell),
	}
	message := summaryMessage(cell)
	switch primary {
	case "error":
		testCase.Error = &xmlOutcome{
			Type:    outcomeType,
			Message: message,
			Text:    detailText(report, cell),
		}
	case "failure":
		testCase.Failure = &xmlOutcome{
			Type:    outcomeType,
			Message: message,
			Text:    detailText(report, cell),
		}
	case "skipped":
		testCase.Skipped = &xmlOutcome{Type: outcomeType, Message: message}
	}
	return testCase, primary
}

// classify scans the aggregate status and every attempt without changing the
// original Vilox status. Error facts take priority over failure, and failure
// over skipped. All facts remain available in the testcase properties.
func classify(cell types.ReportCell) (primary, outcomeType string) {
	if status := firstStatus(cell, "error"); status != "" {
		return "error", status
	}
	if cell.EvidenceIncomplete || anyAttemptEvidenceIncomplete(cell) {
		return "error", "evidence_incomplete"
	}
	if len(cell.CleanupErrors) != 0 {
		return "error", "cleanup_error"
	}
	if status := firstStatus(cell, "failure"); status != "" {
		return "failure", status
	}
	if status := firstStatus(cell, "skipped"); status != "" {
		return "skipped", status
	}
	return "passed", ""
}

func firstStatus(cell types.ReportCell, class string) string {
	if statusClass(cell.Status) == class {
		return cell.Status
	}
	for _, attempt := range cell.Attempts {
		if statusClass(attempt.Status) == class {
			return attempt.Status
		}
	}
	return ""
}

func statusClass(status string) string {
	switch status {
	case "blocked", "interrupted", "unverified":
		return "error"
	case "failed", "unstable":
		return "failure"
	case "skipped", "cancelled":
		return "skipped"
	}
	return "passed"
}

func anyAttemptEvidenceIncomplete(cell types.ReportCell) bool {
	for _, attempt := range cell.Attempts {
		if attempt.EvidenceIncomplete || len(attempt.EvidenceGaps) > 0 {
			return true
		}
	}
	return false
}

func className(cell types.ReportCell) string {
	caseKey := cell.CaseID
	if cell.TestID != "" && !strings.HasSuffix(caseKey, "#"+cell.TestID) {
		caseKey += "#" + cell.TestID
	}
	if cell.AppID != "" {
		caseKey = cell.AppID + "/" + caseKey
	}
	return caseKey
}

func deviceLabel(cell types.ReportCell) string {
	if cell.Platform != "" {
		return cell.Platform + "/" + cell.DeviceID
	}
	return cell.DeviceID
}

func displayName(cell types.ReportCell) string {
	base := cell.Title
	if base == "" {
		base = cell.TestID
	}
	if base == "" {
		base = cell.CaseID
	}
	return base + " [" + deviceLabel(cell) + "]"
}

func seconds(milliseconds int64) string {
	return fmt.Sprintf("%d.%03d", milliseconds/1000, milliseconds%1000)
}

func summaryMessage(cell types.ReportCell) string {
	parts := []string{"status=" + cell.Status}
	if cell.ErrorCode != "" {
		parts = append(parts, "errorCode="+cell.ErrorCode)
	}
	if cell.EvidenceIncomplete {
		parts = append(parts, "evidenceIncomplete=true")
	} else if anyAttemptEvidenceIncomplete(cell) {
		parts = append(parts, "attemptEvidenceIncomplete=true")
	}
	if len(cell.CleanupErrors) != 0 {
		parts = append(parts, fmt.Sprintf("cleanupErrors=%d", len(cell.CleanupErrors)))
	}
	return strings.Join(parts, " ")
}

func buildCellProperties(cell types.ReportCell) *xmlProperties {
	items := make([]xmlProperty, 0, 9+len(cell.Attempts)*6)
	items = append(items, xmlProperty{Name: "caseId", Value: cell.CaseID})
	if cell.TestID != "" {
		items = append(items, xmlProperty{Name: "testId", Value: cell.TestID})
	}
	if cell.Title != "" {
		items = append(items, xmlProperty{Name: "title", Value: cell.Title})
	}
	if cell.AppID != "" {
		items = append(items, xmlProperty{Name: "appId", Value: cell.AppID})
	}
	if cell.Platform != "" {
		items = append(items, xmlProperty{Name: "platform", Value: cell.Platform})
	}
	items = append(items, xmlProperty{Name: "deviceId", Value: cell.DeviceID})
	items = append(items, xmlProperty{Name: "durationMs", Value: strconv.FormatInt(cell.DurationMs, 10)})
	if cell.ErrorCode != "" {
		items = append(items, xmlProperty{Name: "errorCode", Value: cell.ErrorCode})
	}
	items = append(items, xmlProperty{Name: "evidenceIncomplete", Value: strconv.FormatBool(cell.EvidenceIncomplete)})
	for index, cleanup := range cell.CleanupErrors {
		items = append(items, xmlProperty{Name: fmt.Sprintf("cleanupError.%d", index+1), Value: cleanup})
	}
	for index, attempt := range cell.Attempts {
		prefix := fmt.Sprintf("attempt.%d.", index+1)
		items = append(items, xmlProperty{Name: prefix + "number", Value: strconv.FormatInt(attempt.Attempt, 10)})
		items = append(items, xmlProperty{Name: prefix + "status", Value: attempt.Status})
		items = append(items, xmlProperty{Name: prefix + "durationMs", Value: strconv.FormatInt(attempt.DurationMs, 10)})
		if attempt.ErrorCode != "" {
			items = append(items, xmlProperty{Name: prefix + "errorCode", Value: attempt.ErrorCode})
		}
		items = append(items, xmlProperty{Name: prefix + "evidenceIncomplete", Value: strconv.FormatBool(attempt.EvidenceIncomplete)})
		for _, gap := range attempt.EvidenceGaps {
			key := fmt.Sprintf("%sstep.%d.", prefix, gap.Step)
			items = append(items, xmlProperty{Name: key + "evidenceError", Value: gap.Code})
			if len(gap.Missing) > 0 {
				items = append(items, xmlProperty{Name: key + "missing", Value: strings.Join(gap.Missing, ",")})
			}
		}
		items = append(items, xmlProperty{Name: prefix + "evidenceCount", Value: strconv.Itoa(len(attempt.Evidence))})
		for evidenceIndex, reference := range attempt.Evidence {
			items = append(items, xmlProperty{
				Name:  fmt.Sprintf("%sevidence.%d", prefix, evidenceIndex+1),
				Value: reference,
			})
		}
	}
	return &xmlProperties{Items: items}
}

func detailText(report types.RunReport, cell types.ReportCell) string {
	var detail strings.Builder
	fmt.Fprintf(&detail, "runId: %s\n", report.RunID)
	if report.SourceRunID != "" {
		fmt.Fprintf(&detail, "sourceRunId: %s\n", report.SourceRunID)
	}
	fmt.Fprintf(&detail, "caseId: %s\n", cell.CaseID)
	if cell.TestID != "" {
		fmt.Fprintf(&detail, "testId: %s\n", cell.TestID)
	}
	if cell.Title != "" {
		fmt.Fprintf(&detail, "title: %s\n", cell.Title)
	}
	if cell.AppID != "" {
		fmt.Fprintf(&detail, "appId: %s\n", cell.AppID)
	}
	if cell.Platform != "" {
		fmt.Fprintf(&detail, "platform: %s\n", cell.Platform)
	}
	fmt.Fprintf(&detail, "deviceId: %s\n", cell.DeviceID)
	fmt.Fprintf(&detail, "status: %s\n", cell.Status)
	fmt.Fprintf(&detail, "durationMs: %d\n", cell.DurationMs)
	if cell.ErrorCode != "" {
		fmt.Fprintf(&detail, "errorCode: %s\n", cell.ErrorCode)
	}
	fmt.Fprintf(&detail, "evidenceIncomplete: %t\n", cell.EvidenceIncomplete)
	fmt.Fprintf(&detail, "attempts: %d\n", len(cell.Attempts))
	for index, cleanup := range cell.CleanupErrors {
		fmt.Fprintf(&detail, "cleanupError.%d: %s\n", index+1, cleanup)
	}
	for index, attempt := range cell.Attempts {
		fmt.Fprintf(
			&detail,
			"attempt.%d: number=%d status=%s durationMs=%d evidenceIncomplete=%t evidenceCount=%d\n",
			index+1,
			attempt.Attempt,
			attempt.Status,
			attempt.DurationMs,
			attempt.EvidenceIncomplete,
			len(attempt.Evidence),
		)
		if attempt.ErrorCode != "" {
			fmt.Fprintf(&detail, "attempt.%d.errorCode: %s\n", index+1, attempt.ErrorCode)
		}
		for _, gap := range attempt.EvidenceGaps {
			fmt.Fprintf(&detail, "attempt.%d.step.%d: %s missing=%s\n", index+1, gap.Step, gap.Code, strings.Join(gap.Missing, ","))
		}
		for evidenceIndex, reference := range attempt.Evidence {
			fmt.Fprintf(&detail, "attempt.%d.evidence.%d: %s\n", index+1, evidenceIndex+1, reference)
		}
	}
	return detail.String()
}
