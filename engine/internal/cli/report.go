package cli

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
)

// Reporter verdicts come from the original seal. Late reconciliation and mutable
// outer report fields cannot rewrite the outcome that CI is publishing.
func SealedReport(raw json.RawMessage, workspace, runID string) (contracts.RunReport, error) {
	var envelope contracts.RunReport
	if err := contracts.DecodeJSON(raw, &envelope); err != nil {
		return envelope, err
	}
	body, err := base64.StdEncoding.Strict().DecodeString(envelope.SealedPayloadBase64)
	if err != nil {
		return envelope, errors.New("REPORT_SEAL_INVALID")
	}
	hash := sha256.Sum256(body)
	if hex.EncodeToString(hash[:]) != envelope.ManifestHash {
		return envelope, errors.New("REPORT_SEAL_HASH_MISMATCH")
	}
	var original contracts.RunReport
	if err := contracts.DecodeJSON(body, &original); err != nil {
		return original, err
	}
	if original.WorkspaceID != workspace || original.Run.WorkspaceID != workspace || original.Run.RunID != runID || original.Run.SealedAt == "" {
		return original, errors.New("REPORT_SEAL_SCOPE_MISMATCH")
	}
	original.ManifestHash = envelope.ManifestHash
	original.SealedPayloadBase64 = envelope.SealedPayloadBase64
	return original, nil
}

type junitMessage struct {
	Type    string `xml:"type,attr"`
	Message string `xml:"message,attr"`
	Body    string `xml:",chardata"`
}
type junitCase struct {
	Name    string        `xml:"name,attr"`
	Class   string        `xml:"classname,attr"`
	Time    string        `xml:"time,attr,omitempty"`
	Failure *junitMessage `xml:"failure,omitempty"`
	Error   *junitMessage `xml:"error,omitempty"`
	Skipped *junitMessage `xml:"skipped,omitempty"`
	Output  string        `xml:"system-out,omitempty"`
}
type junitProperty struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
}
type junitSuite struct {
	XMLName    xml.Name        `xml:"testsuite"`
	Name       string          `xml:"name,attr"`
	Tests      int             `xml:"tests,attr"`
	Failures   int             `xml:"failures,attr"`
	Errors     int             `xml:"errors,attr"`
	Skipped    int             `xml:"skipped,attr"`
	Properties []junitProperty `xml:"properties>property"`
	Cases      []junitCase     `xml:"testcase"`
}

func JUnit(report contracts.RunReport) ([]byte, error) {
	suite := junitSuite{Name: report.Run.RunID, Properties: []junitProperty{{"vilox.workspaceId", report.WorkspaceID}, {"vilox.manifestHash", report.ManifestHash}, {"vilox.verdict", report.Run.Verdict.Headline}}}
	if report.Run.DefinitionHash != "" {
		suite.Properties = append(suite.Properties, junitProperty{"vilox.definitionHash", report.Run.DefinitionHash})
	}
	projectName := ""
	if project, ok := report.Definition["selectedProject"].(map[string]any); ok {
		projectName, _ = project["name"].(string)
		platform, _ := project["platform"].(string)
		suite.Properties = append(suite.Properties, junitProperty{"vilox.project", projectName}, junitProperty{"vilox.platform", platform})
	}
	for _, cell := range report.Matrix {
		item := junitCase{Name: fmt.Sprintf("%s [%s]", cell.Title, cell.DeviceID), Class: cell.TestID}
		if projectName != "" {
			item.Class = projectName + ":" + cell.TestID
		}
		if cell.Title == "" {
			item.Name = fmt.Sprintf("%s [%s]", cell.TestID, cell.DeviceID)
		}
		duration := time.Duration(0)
		timed := false
		for _, attempt := range report.Attempts {
			if attempt.TestID != cell.TestID || attempt.DeviceID != cell.DeviceID {
				continue
			}
			start, e1 := time.Parse(time.RFC3339Nano, attempt.StartedAt)
			end, e2 := time.Parse(time.RFC3339Nano, attempt.FinishedAt)
			if e1 == nil && e2 == nil && !end.Before(start) {
				duration += end.Sub(start)
				timed = true
			}
		}
		if timed {
			item.Time = fmt.Sprintf("%.6f", duration.Seconds())
		}
		original, _ := json.Marshal(cell)
		item.Output = string(original)
		if !cell.Applicable || cell.Status == "skip" {
			item.Skipped = &junitMessage{Message: strings.Join(cell.Verdict.Reasons, ", ")}
		} else if cell.Verdict.ExitCode != 0 {
			setJUnitVerdict(&item, cell.Verdict)
		}
		suite.Cases = append(suite.Cases, item)
	}
	anyFailure := false
	for _, item := range suite.Cases {
		anyFailure = anyFailure || item.Failure != nil || item.Error != nil
	}
	if report.Run.Verdict.ExitCode != 0 && !anyFailure {
		item := junitCase{Name: "Run finalization", Class: "vilox.lifecycle"}
		setJUnitVerdict(&item, report.Run.Verdict)
		suite.Cases = append(suite.Cases, item)
	}
	for _, item := range suite.Cases {
		suite.Tests++
		if item.Error != nil {
			suite.Errors++
		}
		if item.Failure != nil {
			suite.Failures++
		}
		if item.Skipped != nil {
			suite.Skipped++
		}
	}
	body, err := xml.MarshalIndent(suite, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), body...), nil
}
func setJUnitVerdict(item *junitCase, verdict contracts.Verdict) {
	raw, _ := json.Marshal(verdict)
	message := &junitMessage{Type: verdict.Headline, Message: strings.Join(verdict.Reasons, ", "), Body: string(raw)}
	if verdict.Headline == "fail" || verdict.Headline == "flaky" {
		item.Failure = message
	} else {
		item.Error = message
	}
}
