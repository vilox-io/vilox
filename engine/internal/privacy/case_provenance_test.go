package privacy

import (
	"dev.vilox/engine/internal/contracts"
	"strings"
	"testing"
)

func TestCaseProvenancePreservesTypedLinksAndRedactsBusinessConditions(t *testing.T) {
	pc := &Context{known: map[string]string{"123456": "[redacted]"}}
	origin := contracts.ExplorationOrigin{RunID: "run_123456", AttemptID: "attempt_123456", DeviceID: "device_123456", DefinitionHash: strings.Repeat("ab123456", 8), RecordedRevision: 1, EvidenceRefs: []string{"evidence_123456"}}
	masked := pc.RedactValue(origin).(map[string]any)
	if masked["runId"] != origin.RunID || masked["attemptId"] != origin.AttemptID || masked["deviceId"] != origin.DeviceID || masked["definitionHash"] != origin.DefinitionHash || masked["evidenceRefs"].([]string)[0] != origin.EvidenceRefs[0] {
		t.Fatal("typed exploration links were corrupted", masked)
	}
	ref := contracts.CaseDraftBase{CaseID: "case_123456", Revision: 1}
	attempt := pc.RedactValue(contracts.Attempt{GeneratedDraft: ref}).(map[string]any)
	if attempt["generatedDraft"].(map[string]any)["caseId"] != ref.CaseID {
		t.Fatal("sealed attempt lost its exact draft link", attempt)
	}
	iteration := contracts.CaseIteration{
		Baseline:        contracts.CaseIterationBaseline{CaseID: ref.CaseID, Revision: 1, Source: "old expected 123456", Inputs: map[string]string{"account": "123456"}},
		BaselineVersion: 123456, BaselineHash: origin.DefinitionHash, CandidateHash: origin.DefinitionHash, ChangesHash: origin.DefinitionHash, State: "review_required",
		Changes: []contracts.CaseIterationChange{{Category: "check", Operation: "modify", ID: "check_123456", Before: map[string]any{"text": "123456"}, After: "new 123456"}},
	}
	diff := pc.RedactValue(iteration).(map[string]any)
	baseline := diff["baseline"].(map[string]any)
	if baseline["caseId"] != ref.CaseID || diff["baselineVersion"] != int64(123456) || diff["baselineHash"] != origin.DefinitionHash || diff["candidateHash"] != origin.DefinitionHash || diff["changesHash"] != origin.DefinitionHash {
		t.Fatal("revision-bound difference identity changed", diff)
	}
	if strings.Contains(baseline["source"].(string), "123456") || baseline["inputs"].(map[string]any)["account"] != "[redacted]" {
		t.Fatal("baseline business data bypassed privacy", baseline)
	}
	change := diff["changes"].([]any)[0].(map[string]any)
	if change["before"].(map[string]any)["text"] != "[redacted]" || change["after"] != "new [redacted]" {
		t.Fatal("old/new business conditions bypassed privacy", change)
	}
	spoof := pc.RedactValue(map[string]any{"generatedDraft": map[string]any{"caseId": ref.CaseID}, "explorationOrigin": map[string]any{"definitionHash": origin.DefinitionHash}}).(map[string]any)
	if spoof["generatedDraft"].(map[string]any)["caseId"] == ref.CaseID || spoof["explorationOrigin"].(map[string]any)["definitionHash"] == origin.DefinitionHash {
		t.Fatal("untyped business maps obtained provenance exemptions", spoof)
	}
}
