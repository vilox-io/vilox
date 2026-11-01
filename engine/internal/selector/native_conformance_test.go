package selector

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"testing"

	"dev.vilox/engine/internal/contracts"
)

// The Engine and three native Act backends consume the same semantic corpus.
// Expected facts live at the contract boundary, rather than in four copies.
func TestSharedNativeSelectorSemantics(t *testing.T) {
	raw, err := os.ReadFile("../../../contracts/testdata/native-selector-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Tree  []contracts.UINode `json:"tree"`
		Cases []struct {
			Name        string   `json:"name"`
			Selector    any      `json:"selector"`
			Matches     []string `json:"matches"`
			Unavailable bool     `json:"unavailable"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &corpus); err != nil {
		t.Fatal(err)
	}
	observation := contracts.Observation{Tree: corpus.Tree, TreeComplete: selectorBool(true), TreeStructure: "hierarchical", Projection: contracts.ObserveTree}
	for _, item := range corpus.Cases {
		t.Run(item.Name, func(t *testing.T) {
			nodes, err := CompleteResolve(observation, item.Selector)
			if item.Unavailable {
				if !errors.Is(err, ErrFactsUnavailable) {
					t.Fatalf("unknown fact became a match/absence: %v, %v", nodes, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := selectorIDs(nodes); !reflect.DeepEqual(got, item.Matches) {
				t.Fatalf("got %v, want %v", got, item.Matches)
			}
		})
	}
}
