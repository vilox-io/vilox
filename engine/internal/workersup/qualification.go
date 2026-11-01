package workersup

import (
	"encoding/json"
	"errors"
	"os"
)

type AuthorAnalysis struct {
	SourceGraphHash string               `json:"sourceGraphHash"`
	DependencyProof string               `json:"dependencyProof"`
	Tests           []AuthorTestAnalysis `json:"tests"`
}
type AuthorTestAnalysis struct {
	TestID          string `json:"testId"`
	Hash            string `json:"hash"`
	Setup           bool   `json:"setup"`
	Cleanup         bool   `json:"cleanup"`
	Checks          int    `json:"checks"`
	ModelDependent  bool   `json:"modelDependent"`
	DependencyProof string `json:"dependencyProof"`
}

// Qualification evidence is compiler output bound to the complete immutable
// module graph and selected registrations. Author config cannot grant it.
func ValidateQualification(definition Definition) error {
	raw, err := os.ReadFile(definition.SnapshotPath)
	if err != nil {
		return err
	}
	if Hash(raw) != definition.SnapshotHash {
		return errors.New("DEFINITION_MISMATCH")
	}
	snapshot, err := VerifySnapshot(raw)
	if err != nil {
		return err
	}
	proof := snapshot.AuthorAnalysis
	if proof == nil || proof.DependencyProof != "sdk-only" || len(proof.Tests) != len(snapshot.Manifest) {
		return errors.New("QUALIFICATION_SOURCE_UNPROVEN")
	}
	graph, _ := json.Marshal(map[string]any{"sourceGraph": snapshot.SourceGraph})
	digest, err := SnapshotHash(graph)
	if err != nil || digest != proof.SourceGraphHash {
		return errors.New("QUALIFICATION_SOURCE_UNPROVEN")
	}
	seen := map[string]bool{}
	for _, test := range snapshot.Manifest {
		var analysis *AuthorTestAnalysis
		for index := range proof.Tests {
			candidate := &proof.Tests[index]
			if candidate.TestID == test.TestID {
				if analysis != nil {
					return errors.New("QUALIFICATION_SOURCE_UNPROVEN")
				}
				analysis = candidate
			}
		}
		if analysis == nil || analysis.Hash != test.Hash || seen[test.TestID] {
			return errors.New("QUALIFICATION_SOURCE_UNPROVEN")
		}
		seen[test.TestID] = true
		if analysis.ModelDependent {
			return errors.New("QUALIFICATION_MODEL_DEPENDENCY")
		}
		if analysis.DependencyProof != "sdk-only" {
			return errors.New("QUALIFICATION_SOURCE_UNPROVEN")
		}
		if !analysis.Setup {
			return errors.New("QUALIFICATION_SETUP_REQUIRED")
		}
		if !analysis.Cleanup {
			return errors.New("QUALIFICATION_CLEANUP_REQUIRED")
		}
		if analysis.Checks < 1 || len(test.Options.Requires) == 0 {
			return errors.New("QUALIFICATION_CHECK_REQUIRED")
		}
	}
	return nil
}
