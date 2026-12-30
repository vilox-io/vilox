package contracts

// ReplayInputs contains one source file's static dependency facts. The
// collecting Worker and the non-executing publication inspector share it.
type ReplayInputs struct {
	Imports        []string `json:"imports"`
	DynamicImports []int    `json:"dynamicImports"`
	Mocks          []struct {
		Name     string `json:"name"`
		Response string `json:"response,omitempty"`
	} `json:"mocks"`
	DynamicMocks  []int    `json:"dynamicMocks"`
	Snapshots     []string `json:"snapshots"`
	Paths         []string `json:"paths"`
	DynamicLines  []int    `json:"dynamicLines"`
	OtherLiterals []string `json:"otherLiterals"`
}
